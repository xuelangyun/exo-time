package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"video-stats/internal/media"
	"video-stats/internal/model"
	"video-stats/internal/store"
)

const (
	scanWorkerCount    = 4
	scanBatchSize      = 50
	scanFlushInterval  = 400 * time.Millisecond
	sseThrottleWindow  = 80 * time.Millisecond
)

// Manager 管理磁盘目录扫描任务、进度状态和 SSE 订阅者
type Manager struct {
	store             *store.Store                       // 数据存储实例
	mu                sync.RWMutex                       // 保护当前进度、取消函数与订阅者集合
	progress          model.ScanProgress                 // 当前或最近一次扫描进度
	cancelFunc        context.CancelFunc                 // 用于取消正在进行的扫描
	subscribers       map[chan model.ScanProgress]struct{} // 实时进度 SSE 订阅通道
	lastBroadcastTime time.Time                          // 上次节流推送 SSE 的时间戳
}

// sessionJob 表示待解析与统计文件大小的单个有效工作任务
type sessionJob struct {
	dirPath       string        // 工作目录完整路径
	hasOrbbec     bool          // 是否为奥比设备
	baseVideoPath string        // 时长基准视频路径
	meta          PathMeta      // 已解析的路径业务元数据
	entries       []os.DirEntry // 已读取的工作目录直接子项（避免重复 ReadDir）
	egoEntries    []os.DirEntry // 已读取的 ego 子目录直接子项（若存在）
}

// sessionWorkerResult 表示工作协程的处理产出（记录或异常）
type sessionWorkerResult struct {
	record  model.SessionRecord // 成功解析的记录
	errItem *model.ScanErrorItem // 若失败则附带异常信息
}

// sessionFileStats 表示单次工作目录的文件统计结果
type sessionFileStats struct {
	totalSize     int64 // 全部文件总字节数
	videoSize     int64 // 视频文件总字节数
	baseVideoSize int64 // 时长基准视频自身字节数
	fileCount     int   // 全部文件数
	videoCount    int   // 视频文件数
}

// NewManager 创建扫描管理器实例
func NewManager(st *store.Store) *Manager {
	return &Manager{
		store:       st,
		subscribers: make(map[chan model.ScanProgress]struct{}),
		progress: model.ScanProgress{
			Status:  "idle",
			Message: "就绪",
		},
	}
}

// Subscribe 注册一个新的 SSE 进度订阅通道及取消订阅函数
func (m *Manager) Subscribe() (<-chan model.ScanProgress, func()) {
	ch := make(chan model.ScanProgress, 16)
	m.mu.Lock()
	m.subscribers[ch] = struct{}{}
	snapshot := m.progress
	m.mu.Unlock()

	ch <- snapshot
	unsubscribe := func() {
		m.mu.Lock()
		if _, ok := m.subscribers[ch]; ok {
			delete(m.subscribers, ch)
			close(ch)
		}
		m.mu.Unlock()
	}
	return ch, unsubscribe
}

// GetProgress 返回当前扫描进度快照
func (m *Manager) GetProgress() model.ScanProgress {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.progress
}

// Cancel 请求取消正在运行的扫描任务
func (m *Manager) Cancel() bool {
	m.mu.Lock()
	cancel := m.cancelFunc
	running := m.progress.Running
	m.mu.Unlock()

	if running && cancel != nil {
		cancel()
		return true
	}
	return false
}

// normalizeScanPaths 合并并去重单路径与多路径参数，校验所有目标路径均为有效目录
func normalizeScanPaths(req model.ScanRequest) ([]string, error) {
	rawList := make([]string, 0, len(req.Paths)+1)
	rawList = append(rawList, req.Paths...)
	if strings.TrimSpace(req.Path) != "" {
		rawList = append(rawList, req.Path)
	}

	seen := make(map[string]struct{}, len(rawList))
	cleanPaths := make([]string, 0, len(rawList))
	for _, raw := range rawList {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if runtime.GOOS == "windows" && len(cleaned) == 2 && cleaned[1] == ':' {
			cleaned += `\`
		}

		dedupKey := cleaned
		if runtime.GOOS == "windows" {
			dedupKey = strings.ToLower(cleaned)
		}
		if _, exists := seen[dedupKey]; exists {
			continue
		}

		info, err := os.Stat(cleaned)
		if err != nil {
			return nil, fmt.Errorf("访问扫描路径 %q 失败: %w", cleaned, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("扫描路径 %q 不是文件夹", cleaned)
		}

		seen[dedupKey] = struct{}{}
		cleanPaths = append(cleanPaths, cleaned)
	}

	if len(cleanPaths) == 0 {
		return nil, errors.New("请至少选择一个扫描文件夹")
	}
	return cleanPaths, nil
}

// StartScan 校验目录列表并异步启动高速顺序流水线扫描任务
func (m *Manager) StartScan(req model.ScanRequest) (int64, error) {
	cleanPaths, err := normalizeScanPaths(req)
	if err != nil {
		return 0, err
	}

	joinedPaths := strings.Join(cleanPaths, " ; ")
	category := strings.TrimSpace(req.Category)

	m.mu.Lock()
	if m.progress.Running {
		m.mu.Unlock()
		return 0, errors.New("当前已有扫描任务正在进行，请等待完成或先取消")
	}

	startedAt := time.Now().Format(time.RFC3339)
	scanID, err := m.store.CreateScanLog(joinedPaths, category, req.ForceUpdate, startedAt)
	if err != nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("记录扫描日志失败: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancelFunc = cancel
	m.progress = model.ScanProgress{
		Running:        true,
		ScanID:         scanID,
		ScanPath:       joinedPaths,
		TotalPaths:     len(cleanPaths),
		CurrentPathIdx: 1,
		Status:         "running",
		Message:        fmt.Sprintf("准备扫描 %d 个文件夹...", len(cleanPaths)),
		StartedAt:      startedAt,
	}
	m.mu.Unlock()

	m.broadcastProgress(true)

	go m.runScan(ctx, scanID, cleanPaths, joinedPaths, category, req.ForceUpdate, startedAt)
	return scanID, nil
}

// runScan 执行“顺序目录遍历 -> 并发解析时长与大小 -> 批量写库”的高速扫描流水线
func (m *Manager) runScan(
	ctx context.Context,
	scanID int64,
	paths []string,
	joinedPaths string,
	category string,
	forceUpdate bool,
	startedAt string,
) {
	scanStart := time.Now()
	var errItems []model.ScanErrorItem
	var errMu sync.Mutex
	appendErr := func(item model.ScanErrorItem) {
		errMu.Lock()
		errItems = append(errItems, item)
		errMu.Unlock()
	}

	// 非强制更新时预加载全量业务唯一键，实现 O(1) 内存跳过
	seenKeys := make(map[model.SessionKey]struct{}, 512)
	if !forceUpdate {
		if existing, err := m.store.LoadExistingKeys(); err == nil {
			for _, k := range existing {
				seenKeys[k] = struct{}{}
			}
		}
	}

	jobsCh := make(chan sessionJob, 64)
	resultsCh := make(chan sessionWorkerResult, 64)

	// 启动并发工作协程：负责复用条目统计文件大小与纯 Go 解析 MP4 时长
	var workerWG sync.WaitGroup
	for i := 0; i < scanWorkerCount; i++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for job := range jobsCh {
				if ctx.Err() != nil {
					continue
				}
				dirStats, statErr := collectSessionFilesFast(job.dirPath, job.entries, job.egoEntries, job.baseVideoPath)
				if statErr != nil {
					reason := fmt.Sprintf("统计目录文件失败: %v", statErr)
					resultsCh <- sessionWorkerResult{
						errItem: &model.ScanErrorItem{Path: job.dirPath, Reason: reason},
					}
					continue
				}

				durationSec, durErr := media.ParseMP4Duration(job.baseVideoPath)
				if durErr != nil {
					reason := fmt.Sprintf("解析视频时长失败: %v", durErr)
					resultsCh <- sessionWorkerResult{
						errItem: &model.ScanErrorItem{Path: job.baseVideoPath, Reason: reason},
					}
					continue
				}

				resultsCh <- sessionWorkerResult{
					record: model.SessionRecord{
						WorkDate:           job.meta.WorkDate,
						RawTaskName:        job.meta.RawTaskName,
						SceneName:          job.meta.SceneName,
						Category:           category,
						SessionName:        job.meta.SessionName,
						PersonName:         job.meta.PersonName,
						HeightCm:           job.meta.HeightCm,
						SeqNo:              job.meta.SeqNo,
						HasOrbbec:          job.hasOrbbec,
						DurationSec:        durationSec,
						TotalSizeBytes:     dirStats.totalSize,
						VideoSizeBytes:     dirStats.videoSize,
						BaseVideoSizeBytes: dirStats.baseVideoSize,
						FileCount:          dirStats.fileCount,
						VideoCount:         dirStats.videoCount,
						BaseVideoPath:      job.baseVideoPath,
						DirPath:            job.dirPath,
					},
				}
			}
		}()
	}

	// 启动单个 SQLite 批量写入协程，消除并发写锁并大幅减少事务开销
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		batch := make([]model.SessionRecord, 0, scanBatchSize)
		ticker := time.NewTicker(scanFlushInterval)
		defer ticker.Stop()

		flushBatch := func() {
			if len(batch) == 0 {
				return
			}
			res, upsertErr := m.store.BatchUpsertSessions(batch, forceUpdate)
			if upsertErr != nil {
				for _, rec := range batch {
					appendErr(model.ScanErrorItem{
						Path:   rec.DirPath,
						Reason: fmt.Sprintf("批量写入数据库失败: %v", upsertErr),
					})
				}
				m.addProgressDelta(0, 0, 0, len(batch), "", scanStart)
			} else {
				m.addProgressDelta(res.Added, res.Skipped, res.Updated, 0, "", scanStart)
			}
			batch = batch[:0]
		}

		for {
			select {
			case item, ok := <-resultsCh:
				if !ok {
					flushBatch()
					return
				}
				if item.errItem != nil {
					appendErr(*item.errItem)
					m.addProgressDelta(0, 0, 0, 1, item.errItem.Path, scanStart)
					continue
				}
				batch = append(batch, item.record)
				if len(batch) >= scanBatchSize {
					flushBatch()
				}
			case <-ticker.C:
				flushBatch()
			}
		}
	}()

	// 顺序遍历每个选定的根文件夹，对磁盘顺序读取更友好
	var walkErr error
	for idx, rootPath := range paths {
		if ctx.Err() != nil {
			walkErr = ctx.Err()
			break
		}
		m.setCurrentPathIndex(idx+1, len(paths), rootPath, scanStart)

		err := walkDirFast(ctx, rootPath, func(dirPath string, entries []os.DirEntry) bool {
			isSession, hasOrbbec, baseVideoPath, egoEntries := DetectSessionFromEntries(dirPath, entries)
			if !isSession {
				return true // 继续向下递归子目录
			}

			meta := ExtractPathMeta(dirPath)
			key := model.SessionKey{
				WorkDate:    meta.WorkDate,
				RawTaskName: meta.RawTaskName,
				SessionName: meta.SessionName,
			}

			if _, exists := seenKeys[key]; exists {
				// 已在库中（非强制模式）或本轮多选重叠路径中已处理过，直接极速跳过
				m.recordSkippedFound(dirPath, scanStart)
				return false
			}
			seenKeys[key] = struct{}{}
			m.recordFoundOnly(dirPath, scanStart)

			select {
			case jobsCh <- sessionJob{
				dirPath:       dirPath,
				hasOrbbec:     hasOrbbec,
				baseVideoPath: baseVideoPath,
				meta:          meta,
				entries:       entries,
				egoEntries:    egoEntries,
			}:
			case <-ctx.Done():
			}
			return false
		}, func(path string, err error) {
			appendErr(model.ScanErrorItem{Path: path, Reason: err.Error()})
			m.addProgressDelta(0, 0, 0, 1, path, scanStart)
		})
		if err != nil {
			walkErr = err
			break
		}
	}

	close(jobsCh)
	workerWG.Wait()
	close(resultsCh)
	writerWG.Wait()

	finalStatus := "completed"
	finalMessage := "扫描完成"
	if walkErr != nil {
		if errors.Is(walkErr, context.Canceled) {
			finalStatus = "cancelled"
			finalMessage = "扫描已取消"
		} else {
			finalStatus = "failed"
			finalMessage = fmt.Sprintf("扫描异常结束: %v", walkErr)
			appendErr(model.ScanErrorItem{Path: joinedPaths, Reason: walkErr.Error()})
		}
	}

	errMu.Lock()
	errJSON, _ := json.Marshal(errItems)
	errMu.Unlock()

	elapsedMs := time.Since(scanStart).Milliseconds()
	finishedAt := time.Now().Format(time.RFC3339)

	m.mu.Lock()
	m.progress.Running = false
	m.progress.Status = finalStatus
	m.progress.ElapsedMs = elapsedMs
	m.progress.CurrentDir = ""
	m.progress.Message = fmt.Sprintf("%s（发现 %d，新增 %d，跳过 %d，更新 %d，失败 %d，耗时 %.2fs）",
		finalMessage, m.progress.TotalFound, m.progress.AddedCount,
		m.progress.SkippedCount, m.progress.UpdatedCount, m.progress.FailedCount, float64(elapsedMs)/1000.0)
	m.cancelFunc = nil
	snap := m.progress
	m.mu.Unlock()

	_ = m.store.FinishScanLog(model.ScanLog{
		ID:           scanID,
		ScanPath:     joinedPaths,
		Category:     category,
		ForceUpdate:  forceUpdate,
		Status:       finalStatus,
		TotalFound:   snap.TotalFound,
		AddedCount:   snap.AddedCount,
		SkippedCount: snap.SkippedCount,
		UpdatedCount: snap.UpdatedCount,
		FailedCount:  snap.FailedCount,
		ErrorDetails: string(errJSON),
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
	})

	m.broadcastProgress(true)
}

// walkDirFast 按顺序读取目录并回调判定函数，返回 false 时不再深入该目录
func walkDirFast(
	ctx context.Context,
	dirPath string,
	onDir func(path string, entries []os.DirEntry) bool,
	onErr func(path string, err error),
) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		onErr(dirPath, err)
		return nil
	}

	if !onDir(dirPath, entries) {
		return nil
	}

	subDirs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.EqualFold(name, "$RECYCLE.BIN") || strings.EqualFold(name, "System Volume Information") {
			continue
		}
		subDirs = append(subDirs, name)
	}
	sort.Strings(subDirs)

	for _, name := range subDirs {
		if err := walkDirFast(ctx, filepath.Join(dirPath, name), onDir, onErr); err != nil {
			return err
		}
	}
	return nil
}

// collectSessionFilesFast 复用已读目录条目统计全部文件大小和视频文件大小
func collectSessionFilesFast(
	sessionDir string,
	rootEntries []os.DirEntry,
	egoEntries []os.DirEntry,
	baseVideoPath string,
) (sessionFileStats, error) {
	var stats sessionFileStats
	cleanBase := filepath.Clean(baseVideoPath)

	accumulateEntry := func(parentDir string, entry fs.DirEntry) error {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		sz := info.Size()
		stats.fileCount++
		stats.totalSize += sz

		name := entry.Name()
		if isVideoFile(name) {
			stats.videoCount++
			stats.videoSize += sz
		}
		if strings.EqualFold(filepath.Clean(filepath.Join(parentDir, name)), cleanBase) {
			stats.baseVideoSize = sz
		}
		return nil
	}

	var walkSub func(subDir string, preloaded []os.DirEntry) error
	walkSub = func(subDir string, preloaded []os.DirEntry) error {
		entries := preloaded
		if entries == nil {
			var err error
			entries, err = os.ReadDir(subDir)
			if err != nil {
				return err
			}
		}
		for _, entry := range entries {
			if entry.IsDir() {
				var nestedPreloaded []os.DirEntry
				if egoEntries != nil && strings.EqualFold(entry.Name(), "ego") && strings.EqualFold(filepath.Clean(subDir), filepath.Clean(sessionDir)) {
					nestedPreloaded = egoEntries
				}
				if err := walkSub(filepath.Join(subDir, entry.Name()), nestedPreloaded); err != nil {
					return err
				}
				continue
			}
			if err := accumulateEntry(subDir, entry); err != nil {
				return err
			}
		}
		return nil
	}

	err := walkSub(sessionDir, rootEntries)
	return stats, err
}

// isVideoFile 判断文件名是否为常见视频文件扩展名
func isVideoFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".mov", ".mkv", ".avi", ".mts", ".m4v":
		return true
	default:
		return false
	}
}

func (m *Manager) setCurrentPathIndex(idx, total int, rootPath string, scanStart time.Time) {
	m.mu.Lock()
	m.progress.CurrentPathIdx = idx
	m.progress.TotalPaths = total
	m.progress.CurrentDir = rootPath
	m.progress.ElapsedMs = time.Since(scanStart).Milliseconds()
	m.refreshRunningMessageLocked()
	m.mu.Unlock()
	m.broadcastProgress(true)
}

func (m *Manager) recordSkippedFound(dirPath string, scanStart time.Time) {
	m.mu.Lock()
	m.progress.TotalFound++
	m.progress.SkippedCount++
	m.progress.CurrentDir = dirPath
	m.progress.ElapsedMs = time.Since(scanStart).Milliseconds()
	m.refreshRunningMessageLocked()
	m.mu.Unlock()
	m.broadcastProgress(false)
}

func (m *Manager) recordFoundOnly(dirPath string, scanStart time.Time) {
	m.mu.Lock()
	m.progress.TotalFound++
	m.progress.CurrentDir = dirPath
	m.progress.ElapsedMs = time.Since(scanStart).Milliseconds()
	m.refreshRunningMessageLocked()
	m.mu.Unlock()
	m.broadcastProgress(false)
}

func (m *Manager) addProgressDelta(added, skipped, updated, failed int, currentDir string, scanStart time.Time) {
	m.mu.Lock()
	m.progress.AddedCount += added
	m.progress.SkippedCount += skipped
	m.progress.UpdatedCount += updated
	m.progress.FailedCount += failed
	if currentDir != "" {
		m.progress.CurrentDir = currentDir
	}
	m.progress.ElapsedMs = time.Since(scanStart).Milliseconds()
	m.refreshRunningMessageLocked()
	m.mu.Unlock()
	m.broadcastProgress(false)
}

func (m *Manager) refreshRunningMessageLocked() {
	prefix := "扫描中"
	if m.progress.TotalPaths > 1 {
		prefix = fmt.Sprintf("扫描中 [%d/%d]", m.progress.CurrentPathIdx, m.progress.TotalPaths)
	}
	m.progress.Message = fmt.Sprintf("%s：发现 %d（新增 %d / 跳过 %d / 更新 %d / 失败 %d）· %.1fs",
		prefix, m.progress.TotalFound, m.progress.AddedCount,
		m.progress.SkippedCount, m.progress.UpdatedCount, m.progress.FailedCount,
		float64(m.progress.ElapsedMs)/1000.0)
}

func (m *Manager) broadcastProgress(force bool) {
	m.mu.Lock()
	now := time.Now()
	if !force && now.Sub(m.lastBroadcastTime) < sseThrottleWindow {
		m.mu.Unlock()
		return
	}
	m.lastBroadcastTime = now
	snap := m.progress
	subs := make([]chan model.ScanProgress, 0, len(m.subscribers))
	for ch := range m.subscribers {
		subs = append(subs, ch)
	}
	m.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- snap:
		default:
		}
	}
}
