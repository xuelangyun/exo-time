package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"video-stats/internal/model"
	"video-stats/internal/scanner"
)

// handleBrowseDir 列出可用盘符与指定目录下的子目录，用于前端可视化选择路径
func (s *Server) handleBrowseDir(w http.ResponseWriter, r *http.Request) {
	drives := listAvailableDrives()
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))

	if reqPath == "" {
		defaultEntries := make([]model.DirEntryItem, 0, len(drives))
		for _, d := range drives {
			defaultEntries = append(defaultEntries, model.DirEntryItem{
				Name: d,
				Path: d,
			})
		}
		writeJSON(w, http.StatusOK, model.BrowseDirResponse{
			CurrentPath: "",
			ParentPath:  "",
			Drives:      drives,
			Entries:     defaultEntries,
		})
		return
	}

	cleanPath := filepath.Clean(reqPath)
	// Windows 下单盘符如 "E:" 规范化为 "E:\"
	if runtime.GOOS == "windows" && len(cleanPath) == 2 && cleanPath[1] == ':' {
		cleanPath += `\`
	}

	info, err := os.Stat(cleanPath)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "指定路径不存在或不是目录")
		return
	}

	dirEntries, err := os.ReadDir(cleanPath)
	if err != nil {
		writeError(w, http.StatusForbidden, fmt.Sprintf("读取目录失败: %v", err))
		return
	}

	subDirs := make([]model.DirEntryItem, 0)
	for _, entry := range dirEntries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "$") || strings.EqualFold(name, "System Volume Information") {
			continue
		}
		subDirs = append(subDirs, model.DirEntryItem{
			Name: name,
			Path: filepath.Join(cleanPath, name),
		})
	}
	sort.Slice(subDirs, func(i, j int) bool {
		return strings.ToLower(subDirs[i].Name) < strings.ToLower(subDirs[j].Name)
	})

	parentPath := filepath.Dir(cleanPath)
	if parentPath == cleanPath {
		parentPath = ""
	}

	writeJSON(w, http.StatusOK, model.BrowseDirResponse{
		CurrentPath:       cleanPath,
		ParentPath:        parentPath,
		Drives:            drives,
		Entries:           subDirs,
		SuggestedCategory: scanner.SuggestCategoryFromPath(cleanPath),
	})
}

// listAvailableDrives 枚举当前系统可用的根目录/盘符
func listAvailableDrives() []string {
	if runtime.GOOS != "windows" {
		return []string{"/"}
	}
	drives := make([]string, 0, 8)
	for ch := 'A'; ch <= 'Z'; ch++ {
		root := string(ch) + `:\`
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			drives = append(drives, root)
		}
	}
	return drives
}

// handleScanStart 接收扫描请求并在后台启动扫描
func (s *Server) handleScanStart(w http.ResponseWriter, r *http.Request) {
	var req model.ScanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}

	scanID, err := s.scanner.StartScan(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusAccepted, model.ActionResult{
		Affected: scanID,
		Message:  "扫描任务已启动",
	})
}

// handleScanCancel 取消当前正在进行的扫描
func (s *Server) handleScanCancel(w http.ResponseWriter, r *http.Request) {
	if s.scanner.Cancel() {
		writeJSON(w, http.StatusOK, model.ActionResult{
			Affected: 1,
			Message:  "已发送取消扫描信号",
		})
		return
	}
	writeJSON(w, http.StatusOK, model.ActionResult{
		Affected: 0,
		Message:  "当前没有运行中的扫描任务",
	})
}

// handleScanStatus 返回当前扫描状态快照
func (s *Server) handleScanStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scanner.GetProgress())
}

// handleScanEvents 通过 SSE 实时推送扫描进度
func (s *Server) handleScanEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "当前响应不支持流式推送")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch, unsubscribe := s.scanner.Subscribe()
	defer unsubscribe()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case prog, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(prog)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}

// handleScanLogs 返回最近 50 次扫描历史记录
func (s *Server) handleScanLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.store.ListScanLogs(50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

// handleGetScanDuplicates 查询指定扫描任务记录的相对路径重复对比列表
func (s *Server) handleGetScanDuplicates(w http.ResponseWriter, r *http.Request) {
	scanIDStr := strings.TrimSpace(r.URL.Query().Get("scan_id"))
	scanID, err := strconv.ParseInt(scanIDStr, 10, 64)
	if err != nil || scanID <= 0 {
		writeError(w, http.StatusBadRequest, "无效的 scan_id 参数")
		return
	}

	logItem, err := s.store.GetScanLog(scanID)
	if err != nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("未找到扫描记录: %v", err))
		return
	}

	items := make([]model.ScanDuplicateItem, 0)
	if strings.TrimSpace(logItem.DuplicateDetails) != "" {
		if err := json.Unmarshal([]byte(logItem.DuplicateDetails), &items); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("解析重复明细失败: %v", err))
			return
		}
	}
	writeJSON(w, http.StatusOK, items)
}

// handleResolveDuplicates 对指定扫描记录中勾选的重复项执行忽略、补全环境路径或覆盖更新
func (s *Server) handleResolveDuplicates(w http.ResponseWriter, r *http.Request) {
	var req model.ResolveDuplicatesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}

	resp, err := s.scanner.ResolveDuplicates(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
