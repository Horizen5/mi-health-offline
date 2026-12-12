package main

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// runServe 无窗口调试模式：把同一套内嵌前端 + /api 接口挂到本地端口，
// 便于用无头浏览器截图核验界面，不创建任何窗口。
//
//	MiHealthOffline_v0.2.6.exe --serve 8899
func runServe(arg string) {
	port := 8899
	if arg != "" {
		if n, err := strconv.Atoi(arg); err == nil && n > 0 {
			port = n
		}
	}

	app := NewApp()
	app.openStore() // 只初始化数据层，不碰 Wails 运行时

	sub, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		fmt.Println("嵌入资源缺失:", err)
		os.Exit(1)
	}
	fileServer := http.FileServer(http.FS(sub))

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if !app.api.Handle(w, r) {
			w.WriteHeader(http.StatusNotFound)
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 单页应用：找不到静态文件就回 index.html
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if f, err := sub.Open(p); err != nil {
				r.URL.Path = "/"
			} else {
				f.Close()
			}
		}
		fileServer.ServeHTTP(w, r)
	})

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Println("端口占用:", err)
		os.Exit(1)
	}
	fmt.Printf("SERVE %s\n", addr)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fmt.Println("HTTP 服务异常退出:", err)
		os.Exit(1)
	}
}

var _ = context.Background // keep context import for future hooks
