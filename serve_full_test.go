package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v2/pkg/assetserver"
	assetopt "github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

type fakeRuntime struct{}

func (fakeRuntime) DesktopIPC() []byte          { return []byte("/*ipc*/") }
func (fakeRuntime) WebsocketIPC() []byte        { return []byte("/*ws*/") }
func (fakeRuntime) RuntimeDesktopJS() []byte    { return []byte("window.runtime=window.runtime||{};") }

// 走完整的 AssetServer 链路（含 HTML 处理与运行时脚本注入），确认页面最终形态。
func TestAssetServerFull(t *testing.T) {
	as, err := assetserver.NewAssetServer(
		`{"main":{"App":{"AppStatus":0}}}`,
		assetopt.Options{Assets: assets, Middleware: debugMiddleware},
		false,
		noopLogger{},
		fakeRuntime{},
	)
	if err != nil {
		t.Fatalf("NewAssetServer: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	as.ServeHTTP(rec, req)

	body := rec.Body.String()
	t.Logf("status=%d type=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), len(body))
	t.Logf("runtime.js=%v ipc.js=%v wailsbindings=%v 我们的脚本=%v",
		strings.Contains(body, "/wails/runtime.js"),
		strings.Contains(body, "/wails/ipc.js"),
		strings.Contains(body, "wailsbindings"),
		strings.Contains(body, "FrontendReady"),
	)
	if rec.Code != 200 {
		t.Fatalf("状态码 %d，内容片段: %s", rec.Code, body[:min(300, len(body))])
	}
	if !strings.Contains(body, "/wails/runtime.js") {
		t.Fatalf("运行时不脚本未注入")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
