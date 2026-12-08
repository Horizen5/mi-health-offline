package main

import (
	"embed"
	"net/http"
	"os"
	"strconv"

	"syncapp/internal/pathx"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

// appVersion 与 wails.json 的 productVersion 保持一致
const appVersion = "0.2.5"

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
		Title:            "MiHealth Offline · 离线数据看板 v" + appVersion,
		Width:            1320,
		Height:           880,
		MinWidth:         1040,
		MinHeight:        700,
		BackgroundColour: &options.RGBA{R: 243, G: 244, B: 246, A: 1},
		AssetServer: &assetserver.Options{
			Assets: assets,
			// 先过调试日志，再让 /api/* 走内置看板接口，其余交给静态资源
			Middleware: func(next http.Handler) http.Handler {
				return debugMiddleware(app.Middleware(next))
			},
		},
		Windows: &windows.Options{
			// WebView2 的用户数据也收进 %LocalAppData%\MiHealthOffline\webview2_cache，
			// 否则 Edge 会在 exe 同级（也就是桌面）建一个 .WebView2 文件夹。
			WebviewUserDataPath: pathx.WebviewDir(),
			/* 硬件加速：本机是 AMD RX 6700 XT，之前关掉 GPU 是排查空白的遗留设置。
			   关掉后 WebView2 退回软件合成，滚动、图表悬停、弹窗过渡全部走 CPU 光栅，
			   掉帧几乎都出在这里。现在默认交给 GPU，只有在缺少 D3D 的环境才会自动降级。 */
			WebviewGpuIsDisabled: false,
		},
		OnStartup: app.startup,
		Bind:      []interface{}{app},
	})
	if err != nil {
		println("启动失败:", err.Error())
	}
}
