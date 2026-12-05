package main

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 调试用：MIFIT_DEBUG=1 时把资源请求与绑定调用写入 %TEMP%\mifit_http.log。
var debugLogMu sync.Mutex

func debugEnabled() bool { return os.Getenv("MIFIT_DEBUG") == "1" }

func debugWrite(line string) {
	if !debugEnabled() {
		return
	}
	debugLogMu.Lock()
	defer debugLogMu.Unlock()
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "mifit_http.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(time.Now().Format("15:04:05.000") + " " + line + "\n")
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = 200
	}
	return r.ResponseWriter.Write(b)
}

func debugMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if debugEnabled() {
			debugWrite("HTTP " + r.Method + " " + r.URL.Path + " -> " + http.StatusText(rec.status))
		}
	})
}
