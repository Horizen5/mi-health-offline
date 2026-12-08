package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v2/pkg/assetserver"
	assetopt "github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

type noopLogger struct{}

func (noopLogger) Debug(string, ...interface{}) {}
func (noopLogger) Error(string, ...interface{}) {}

// 模拟 WebView 请求首页，检查真正下发给页面的 HTML 是否包含我们的界面与运行时注入。
func TestServeIndex(t *testing.T) {
	h, err := assetserver.NewAssetHandler(assetopt.Options{Assets: assets, Middleware: debugMiddleware}, noopLogger{})
	if err != nil {
		t.Fatalf("NewAssetHandler: %v", err)
	}

	for _, path := range []string{"/", "/index.html"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		body := rec.Body.String()
		t.Logf("path=%s status=%d type=%q len=%d", path, rec.Code, rec.Header().Get("Content-Type"), len(body))
		t.Logf("  含 runtime.js: %v, 含 IPC: %v, 含我们的标题: %v, 含 FrontendReady: %v, 含 Wails 默认页: %v",
			strings.Contains(body, "/wails/runtime.js"),
			strings.Contains(body, "/wails/ipc.js"),
			strings.Contains(body, "MiHealth Offline"),
			strings.Contains(body, "FrontendReady"),
			strings.Contains(body, "Wails"),
		)
		if len(body) < 200 {
			t.Logf("  内容过短：%q", body)
		}
	}
}
