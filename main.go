package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"video-stats/internal/scanner"
	"video-stats/internal/server"
	"video-stats/internal/store"
)

func main() {
	addr := flag.String("addr", "0.0.0.0:8080", "HTTP 服务监听地址（默认监听所有网卡）")
	dbPath := flag.String("db", "./video_stats.db", "SQLite 数据库文件路径")
	openBrowser := flag.Bool("open", true, "启动后是否自动在默认浏览器打开可视化看板")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("初始化数据库失败: %v", err)
	}
	defer st.Close()

	mgr := scanner.NewManager(st)
	srv, err := server.New(st, mgr)
	if err != nil {
		log.Fatalf("初始化 HTTP 服务失败: %v", err)
	}

	shutdownCh := make(chan struct{}, 1)
	srv.SetShutdownHandler(func() {
		select {
		case shutdownCh <- struct{}{}:
		default:
		}
	})

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	browserURL := localBrowserURL(*addr)
	log.Printf("视频与场景统计系统已启动，监听地址：%s（本机访问：%s，数据库：%s）", *addr, browserURL, *dbPath)

	if *openBrowser {
		go func() {
			time.Sleep(350 * time.Millisecond)
			openSystemBrowser(browserURL)
		}()
	}

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP 服务监听失败: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case <-stop:
	case <-shutdownCh:
	}

	log.Println("正在安全关闭服务并等待数据落盘...")
	mgr.CancelAndWait(5 * time.Second)
	mgr.CloseSubscribers()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	_ = st.Close()
	log.Println("服务已安全退出")
}

// openSystemBrowser 使用系统默认浏览器打开指定地址
func openSystemBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}


// localBrowserURL 将通配监听地址转换为本机浏览器可访问的地址。
func localBrowserURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
