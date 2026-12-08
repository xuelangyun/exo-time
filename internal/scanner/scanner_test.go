package scanner

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"video-stats/internal/model"
	"video-stats/internal/store"
)

// buildValidTestMP4 构造可供纯 Go 解析的最小合法 MP4 文件（指定毫秒时长）
func buildValidTestMP4(durationMs uint32) []byte {
	makeBox := func(boxType string, payload []byte) []byte {
		var buf bytes.Buffer
		_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(payload)))
		buf.WriteString(boxType)
		buf.Write(payload)
		return buf.Bytes()
	}

	mvhd := make([]byte, 100)
	mvhd[0] = 0
	binary.BigEndian.PutUint32(mvhd[12:16], 1000)
	binary.BigEndian.PutUint32(mvhd[16:20], durationMs)

	ftyp := makeBox("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	moov := makeBox("moov", makeBox("mvhd", mvhd))
	return append(ftyp, moov...)
}

// waitScanDone 轮询等待异步扫描任务完成
func waitScanDone(t *testing.T, mgr *Manager) model.ScanProgress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p := mgr.GetProgress()
		if !p.Running && p.Status != "running" {
			return p
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("等待扫描任务结束超时")
	return model.ScanProgress{}
}

func TestScanDuplicateDetectionAndResolution(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "scan_dup.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 创建两套目录（相同日期/任务/工作目录，模拟不同磁盘拷贝）
	rootA := filepath.Join(tmpDir, "diskA")
	rootB := filepath.Join(tmpDir, "diskB")
	rel := filepath.Join("20261201", "无锡市-T01-叠衣服-奥比-gopro01", "alice-165-1")

	sessA := filepath.Join(rootA, rel, "ego")
	sessB := filepath.Join(rootB, rel, "ego")
	if err := os.MkdirAll(sessA, 0o755); err != nil {
		t.Fatalf("创建目录 A 失败: %v", err)
	}
	if err := os.MkdirAll(sessB, 0o755); err != nil {
		t.Fatalf("创建目录 B 失败: %v", err)
	}

	if err := os.WriteFile(filepath.Join(sessA, "ego_left_0001.mp4"), buildValidTestMP4(10000), 0o644); err != nil {
		t.Fatalf("写入视频 A 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessB, "ego_left_0001.mp4"), buildValidTestMP4(25000), 0o644); err != nil {
		t.Fatalf("写入视频 B 失败: %v", err)
	}

	mgr := NewManager(st)

	// 1. 首次扫描 rootA：正常入库 1 条
	if _, err := mgr.StartScan(model.ScanRequest{Paths: []string{rootA}, Category: "家居"}); err != nil {
		t.Fatalf("启动首次扫描失败: %v", err)
	}
	p1 := waitScanDone(t, mgr)
	if p1.AddedCount != 1 || p1.DuplicateCount != 0 {
		t.Fatalf("首次扫描结果异常: %+v", p1)
	}

	// 2. 二次扫描 rootB：命中相对路径重复
	scanID2, err := mgr.StartScan(model.ScanRequest{Paths: []string{rootB}, Category: "工业"})
	if err != nil {
		t.Fatalf("启动第二次扫描失败: %v", err)
	}
	p2 := waitScanDone(t, mgr)
	if p2.DuplicateCount != 1 || p2.AddedCount != 0 {
		t.Fatalf("第二次扫描应检出 1 条重复记录: %+v", p2)
	}

	logItem, err := st.GetScanLog(scanID2)
	if err != nil {
		t.Fatalf("读取第二次扫描日志失败: %v", err)
	}
	var dupItems []model.ScanDuplicateItem
	if err := json.Unmarshal([]byte(logItem.DuplicateDetails), &dupItems); err != nil || len(dupItems) != 1 {
		t.Fatalf("重复明细解析失败: items=%+v err=%v", dupItems, err)
	}
	relKey := dupItems[0].RelDirPath

	// 3. 测试 merge_path（补充当前环境路径）
	resMerge, err := mgr.ResolveDuplicates(model.ResolveDuplicatesRequest{
		ScanID:      scanID2,
		RelDirPaths: []string{relKey},
		Action:      "merge_path",
	})
	if err != nil || resMerge.Processed != 1 || resMerge.Items[0].Resolution != "path_merged" {
		t.Fatalf("补充路径处理失败: %+v err=%v", resMerge, err)
	}

	// 4. 测试 overwrite（用新目录数据覆盖更新，时长由 10s 变为 25s）
	resOver, err := mgr.ResolveDuplicates(model.ResolveDuplicatesRequest{
		ScanID:      scanID2,
		RelDirPaths: []string{relKey},
		Action:      "overwrite",
	})
	if err != nil || resOver.Processed != 1 || resOver.Items[0].Resolution != "overwritten" {
		t.Fatalf("覆盖更新处理失败: %+v err=%v", resOver, err)
	}

	listed, err := st.QuerySessions(model.SessionFilter{})
	if err != nil || len(listed.Items) != 1 {
		t.Fatalf("查询覆盖后记录失败: %v", err)
	}
	if listed.Items[0].DurationSec < 24.9 || listed.Items[0].DurationSec > 25.1 {
		t.Fatalf("期望覆盖后时长约为 25s，实际=%.2f", listed.Items[0].DurationSec)
	}

	// 5. 测试 ignore（忽略跳过）
	resIgnore, err := mgr.ResolveDuplicates(model.ResolveDuplicatesRequest{
		ScanID:      scanID2,
		RelDirPaths: []string{relKey},
		Action:      "ignore",
	})
	if err != nil || resIgnore.Processed != 1 || resIgnore.Items[0].Resolution != "ignored" {
		t.Fatalf("忽略处理失败: %+v err=%v", resIgnore, err)
	}
}

func TestCloseSubscribersAndCancelAndWait(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "close_sub.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	mgr := NewManager(st)
	ch, _ := mgr.Subscribe()
	// 读取初始快照
	<-ch

	mgr.CloseSubscribers()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("期望订阅通道在 CloseSubscribers 后被关闭")
		}
	case <-time.After(time.Second):
		t.Fatal("等待订阅通道关闭超时")
	}

	if !mgr.CancelAndWait(time.Second) {
		t.Fatal("空闲状态下 CancelAndWait 应直接返回 true")
	}
}
