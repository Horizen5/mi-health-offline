package main

import (
	"embed"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

// appVersion 与 wails.json 的 productVersion 保持一致
const appVersion = "1.5.0"

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	for i, arg := range os.Args[1:] {
		switch arg {
		case "--selftest":
			runSelfTest()
			return
		case "--serve":
			next := ""
			if i+2 < len(os.Args) {
				next = os.Args[i+2]
			}
			runServe(next)
			return
		case "--sync":
			// --sync [天数]：无窗口同步，缺省为增量
			days := 0
			if i+2 < len(os.Args) {
				if n, err := strconv.Atoi(os.Args[i+2]); err == nil {
					days = n
				}
			}
			runHeadlessSync(days)
			return
		}
	}

	app := NewApp()

	err := wails.Run(&options.App{
		Title:            "小米运动健康 · 数据看板 v" + appVersion,
		Width:            1320,
		Height:           880,
		MinWidth:         1040,
		MinHeight:        700,
		BackgroundColour: &options.RGBA{R: 245, G: 246, B: 248, A: 1},
		AssetServer: &assetserver.Options{
			Assets: assets,
			// 先过调试日志，再让 /api/* 走内置看板接口，其余交给静态资源
			Middleware: func(next http.Handler) http.Handler {
				return debugMiddleware(app.Middleware(next))
			},
		},
		Windows: &windows.Options{
			// 显式指定 WebView2 用户数据目录，避免默认路径不可写导致浏览器进程启动失败
			WebviewUserDataPath:  filepath.Join(os.Getenv("LOCALAPPDATA"), "MiFitSync", "WebView2"),
			WebviewGpuIsDisabled: true,
		},
		OnStartup: app.startup,
		Bind:      []interface{}{app},
	})
	if err != nil {
		println("启动失败:", err.Error())
	}
}
