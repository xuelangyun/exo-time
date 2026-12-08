package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"video-stats/internal/scanner"
	"video-stats/internal/store"
)

func TestSystemShutdownEndpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "srv_shutdown.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	mgr := scanner.NewManager(st)
	srv, err := New(st, mgr)
	if err != nil {
		t.Fatalf("创建 HTTP 服务失败: %v", err)
	}

	// 未设置退出回调时返回 501
	reqUnset := httptest.NewRequest(http.MethodPost, "/api/system/shutdown", nil)
	recUnset := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnset, reqUnset)
	if recUnset.Code != http.StatusNotImplemented {
		t.Fatalf("期望未注入回调时返回 501，实际=%d", recUnset.Code)
	}

	var callCount atomic.Int32
	doneCh := make(chan struct{})
	srv.SetShutdownHandler(func() {
		if callCount.Add(1) == 1 {
			close(doneCh)
		}
	})

	// 连续调用两次均应返回 200 且回调只触发一次
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/system/shutdown", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次安全退出请求失败: code=%d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}

	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("等待安全退出回调触发超时")
	}

	time.Sleep(150 * time.Millisecond)
	if got := callCount.Load(); got != 1 {
		t.Fatalf("期望安全退出回调幂等触发 1 次，实际=%d", got)
	}
}
