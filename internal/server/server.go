package server

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"sync"

	"video-stats/internal/scanner"
	"video-stats/internal/store"
	"video-stats/web"
)

// ErrorResponse 表示统一的接口错误响应结构
type ErrorResponse struct {
	Error string `json:"error"` // 错误描述信息
}

// Server 封装 HTTP 服务、数据库存储与扫描管理器
type Server struct {
	store        *store.Store     // SQLite 存储
	scanner      *scanner.Manager // 扫描任务管理器
	mux          *http.ServeMux   // HTTP 路由复用器
	shutdownMu   sync.RWMutex     // 保护安全退出回调函数
	onShutdown   func()           // 触发服务优雅退出的回调
	shutdownOnce sync.Once        // 确保安全退出回调仅执行一次
}

// New 创建并注册全部 API 与静态页面路由
func New(st *store.Store, mgr *scanner.Manager) (*Server, error) {
	s := &Server{
		store:   st,
		scanner: mgr,
		mux:     http.NewServeMux(),
	}

	// API 路由
	s.mux.HandleFunc("GET /api/fs/browse", s.handleBrowseDir)
	s.mux.HandleFunc("POST /api/scan/start", s.handleScanStart)
	s.mux.HandleFunc("POST /api/scan/cancel", s.handleScanCancel)
	s.mux.HandleFunc("GET /api/scan/status", s.handleScanStatus)
	s.mux.HandleFunc("GET /api/scan/events", s.handleScanEvents)
	s.mux.HandleFunc("GET /api/scan/logs", s.handleScanLogs)
	s.mux.HandleFunc("GET /api/scan/duplicates", s.handleGetScanDuplicates)
	s.mux.HandleFunc("POST /api/scan/duplicates/resolve", s.handleResolveDuplicates)
	s.mux.HandleFunc("GET /api/settings/env", s.handleGetEnvSettings)
	s.mux.HandleFunc("POST /api/settings/env", s.handleSaveEnvSettings)
	s.mux.HandleFunc("POST /api/settings/ffprobe/test", s.handleTestFFprobe)
	s.mux.HandleFunc("POST /api/system/shutdown", s.handleSystemShutdown)
	s.mux.HandleFunc("GET /api/stats/dashboard", s.handleDashboardStats)
	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/sessions/category", s.handleBatchUpdateCategory)
	s.mux.HandleFunc("POST /api/sessions/delete", s.handleBatchDeleteSessions)
	s.mux.HandleFunc("GET /api/export/csv", s.handleExportCSV)

	// 内嵌前端静态资源
	subFS, err := fs.Sub(web.StaticFS, "static")
	if err != nil {
		return nil, err
	}
	s.mux.Handle("/", http.FileServer(http.FS(subFS)))

	return s, nil
}

// SetShutdownHandler 注入页面触发安全退出时的优雅停机回调函数
func (s *Server) SetShutdownHandler(fn func()) {
	s.shutdownMu.Lock()
	s.onShutdown = fn
	s.shutdownMu.Unlock()
}

// Handler 返回带安全响应头的 HTTP Handler
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		s.mux.ServeHTTP(w, r)
	})
}

// writeJSON 输出标准 JSON 响应
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeError 输出具名错误 JSON 响应
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}
