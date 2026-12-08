package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"time"

	"video-stats/internal/media"
	"video-stats/internal/model"
	"video-stats/internal/store"
)

// handleGetEnvSettings 返回当前服务端运行环境以及按操作系统区分的 ffprobe 配置列表
func (s *Server) handleGetEnvSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetEnvSettings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.EnvSettingsResponse{
		CurrentOS: store.NormalizeOS(runtime.GOOS),
		Settings:  settings,
	})
}

// handleSaveEnvSettings 保存各操作系统环境的 ffprobe 路径配置
func (s *Server) handleSaveEnvSettings(w http.ResponseWriter, r *http.Request) {
	var req model.SaveEnvSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}
	if len(req.Settings) == 0 {
		writeError(w, http.StatusBadRequest, "请提供至少一项环境配置")
		return
	}
	if err := s.store.SaveEnvSettings(req.Settings); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, model.ActionResult{
		Affected: int64(len(req.Settings)),
		Message:  "环境配置已保存",
	})
}

// handleTestFFprobe 检测当前服务端环境中指定或默认的 ffprobe 路径是否可用
func (s *Server) handleTestFFprobe(w http.ResponseWriter, r *http.Request) {
	var req model.FFprobeTestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体 JSON 格式错误")
		return
	}

	currentOS := store.NormalizeOS(runtime.GOOS)
	targetPath := strings.TrimSpace(req.FFprobePath)
	resolved, versionLine, err := media.TestFFprobePath(targetPath)
	if err != nil {
		writeJSON(w, http.StatusOK, model.FFprobeTestResponse{
			OK:           false,
			CurrentOS:    currentOS,
			ResolvedPath: resolved,
			Message:      fmt.Sprintf("检测失败：%v", err),
		})
		return
	}

	writeJSON(w, http.StatusOK, model.FFprobeTestResponse{
		OK:           true,
		CurrentOS:    currentOS,
		ResolvedPath: resolved,
		Version:      versionLine,
		Message:      fmt.Sprintf("ffprobe 可用：%s", resolved),
	})
}

// handleSystemShutdown 接收页面安全退出请求，先返回确认响应再异步触发进程优雅停机
func (s *Server) handleSystemShutdown(w http.ResponseWriter, r *http.Request) {
	s.shutdownMu.RLock()
	fn := s.onShutdown
	s.shutdownMu.RUnlock()

	if fn == nil {
		writeError(w, http.StatusNotImplemented, "当前运行模式不支持页面远程关闭")
		return
	}

	writeJSON(w, http.StatusOK, model.ActionResult{
		Affected: 1,
		Message:  "正在安全保存数据并退出服务",
	})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}

	go func() {
		// 留出短暂缓冲确保 HTTP 响应已完整送达浏览器
		time.Sleep(120 * time.Millisecond)
		s.shutdownOnce.Do(fn)
	}()
}
