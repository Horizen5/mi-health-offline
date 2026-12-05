# 小米运动健康 · 数据看板（Go + Wails）

Windows 桌面程序：主界面是完整的健康数据看板（步数/心率/血氧/睡眠/压力/运动），
账号胶囊在顶栏右侧，点开才出现扫码登录与同步弹窗。**打开即看板，不会用扫码页占屏**。

## 环境

- Go 1.23+（modernc.org/sqlite 需要 1.26 工具链时由 GOTOOLCHAIN 自动补）
- Wails CLI 2.10.1
- `CGO_ENABLED=0`、`GOPROXY=https://goproxy.cn,direct`
- 依赖 WebView2 运行时（Windows 11 自带）

## 构建

```
wails build -clean -ldflags="-s -w"
```

产物：`build/bin/小米运动健康离线版_v0.2.2.exe`（单文件，约 20.8 MB，含中文字体与 SQLite 驱动与官方图标）。

## 界面规范（v0.2.2）

- **弹窗两种形态**：未登录只有二维码卡片（圆角 + 柔和阴影）、状态胶囊「请使用小米运动健康 App 扫码」、
  次要的「刷新二维码」；已登录换成账号卡 + 分段式同步范围 + 居中橙色「立即同步」。
  弹窗内不出现任何路径/文件名/终端日志，底部只留一行提示与低调的「查看日志」折叠开关（默认收起）。
- **顶栏控件**（日期 / 今 / 日历 / 范围 / 主题 / 设置 / 账号胶囊）统一 36px 高、10px 圆角、1px 细边（`--ctl-bd`），
  原生 `select` 一律 `appearance:none` + 官方细线条箭头，绝不出现系统下拉外观。
- **图标语言**：主题切换用 1.75px 细描边单色线性图标（moon/sun 靠 `currentColor` 跟随主题），
  与日历按钮的官方线性图标同视觉重量；日/夜两版位图只在对应主题下渲染。
- 弹窗 logo 与品牌 logo 统一用 `assets/icons/mi_app_icon.png`（APK `res/bTA.webp` 512 缩放）。

> 坑：`button.icon img { display:block }` 的特异性 (0,1,2) 会压过 `.i-n { display:none }` (0,1,0)，
> 夜间版白色日历图标因此在浅色主题下也被画出，表现为「日历按钮右侧一块空白」。改图标显隐这类规则时，
> 选择器要写成 `.calbtn img.i-n`（0,2,1）这种能压住父级 `button.icon` 的形式。

## 结构

```
main.go               Wails 配置（窗口、资源服务、/api 中间件、--selftest / --serve）
app.go                绑定方法：登录、同步、状态、日志；数据层在构造期同步就绪
selftest.go           --selftest 无窗口自检（二维码 + 11 个看板接口）
serve.go              --serve 无窗口调试：内嵌前端 + /api 挂到本地端口，便于无头截图核验
internal/mifit/       小米云端协议（纯标准库，RC4/签名/长轮询/数据清洗）
internal/dash/        看板数据层
  store.go             只读 SQLite（modernc.org/sqlite）+ 元信息 + 日历索引
  queries.go           与 local_server.py 完全一致的 JSON 契约（11 个接口）
  api.go               /api 路由 + Wails AssetServer 中间件
  import.go            synced_data/*.json → health.db 的增量导入
frontend/dist/        看板前端（复制自 web_preview/static，另加 shell.css / shell.js）
build/appicon.png     Wails 图标源（官方 480x480 启动图缩放）
build/windows/icon.ico 16/24/32/48/64/128/256 多尺寸
```

## 数据目录

旧版本把库和同步数据写在 exe 同级（exe 放在桌面上时，桌面会铺出几百 MB）。现在统一收进
Windows 标准缓存目录，exe 本身可以随便挪：

```
%LocalAppData%\MiHealthOffline\
  config\           sync_config.json / user_avatar.jpg / app_settings.json
  data\             health.db / synced_data\
  webview2_cache\   Edge WebView2 用户数据
```

库路径默认 `data\health.db`，可在设置中心迁移到其它目录（迁移后会校验数据完整性并写入
`app_settings.json`，后续升级不需要重设）。`MI_HEALTH_DB` 环境变量仅用于调试时临时指定。

没有任何库时用内存空库：看板照常渲染骨架，数值显示 `0` / `--`，图表空态。

## 登录 / 同步

- 二维码：`GET account.xiaomi.com/longPolling/loginUrl?_qrsize=480&qs=?sid=miothealth&_json=true&callback=https://sts-hlth.io.mi.com/healthapp/sts`
  （callback 必须是 `sts-hlth.io.mi.com`；用 `sts.api.io.mi.com` 会被判 `10025 Callback连接不合法`）
- 长轮询：`lp` 地址返回 `userId` + `passToken` + `cUserId` 即确认
- 换票：`GET /pass/serviceLogin?_json=true&sid=miothealth`（Cookie: userId / cUserId / passToken）
  → 拿 `ssecurity` 与 STS location → 302 的 `Set-Cookie` 取 `serviceToken`
- **所有 passport JSON 用 `json.Decoder.UseNumber()` 解析**：`userId` 是 10 位整数，
  用 `float64` 再 `%v` 会变成 `1e+09` 这类科学计数法，写进 cookie 就是错的账号，换取时报
  `code=70016 登录验证失败`。数字一律按原始字面量（`json.Number`）传递。
- 数据：`POST https://hlth.io.mi.com/app/v1/data/get_fitness_data_by_time`
  表单 `data` / `rc4_hash__` / `signature` / `_nonce`，全 RC4 加密，响应 base64(RC4) JSON
- 运动记录：`POST /app/v1/data/get_sport_records_by_time`

## 运行时产物（`%LocalAppData%\MiHealthOffline\`）

| 路径 | 说明 |
| --- | --- |
| `sync_config.json` | 账号 ID / cUserId / 地区 + AES-GCM 加密凭据，下次打开免扫码 |
| `health.db` | 同步导入的看板库（daily_summary / vital_samples / sleep_stages / workout_records） |
| `synced_data/manifest.json` | 同步清单：窗口、计数、文件、错误 |
| `synced_data/{daily_activity,sleep,heart_rate,resting_heart_rate,spo2,stress,workouts,...}.json` | 清洗后数据 |
| `synced_data/raw/*.json` | 云端原始 `data_list` |

每个数据文件形态为 `{type, generated_at, count, records:[...]}`。

## 调试 / 核验

- `exe --selftest`：不开窗口，验证二维码 + 11 个看板接口，结果写 `%TEMP%\mifit_selftest.json`
- `exe --serve 8899`：不开窗口，把内嵌前端 + `/api` 挂到 `127.0.0.1:8899`，配合无头浏览器截图
- exe 同级放 `ui_autotest.flag`：界面启动后自动打开登录弹窗并出码，把结果写进就绪标记（仅自检用）
- 就绪标记：`%TEMP%\mifit_ui_ready.txt`
- `MIFIT_DEBUG=1`：资源请求与绑定调用写入 `%TEMP%\mifit_http.log`
- `go test ./internal/dash`：导入链路（同步 JSON → health.db → 接口数值）

## 测试

```
go test ./internal/mifit   # RC4 / 签名 / 密文逐字节比对（RUN_LIVE=1 LIVE_UID=<id> 走联网用例）
go test ./internal/dash    # JSON 契约 + 导入链路
```

## 注意

- 云端接口为逆向所得，小米改版后可能失效；只读、低频，勿用于采集他人数据。
- 云端同步拿不到逐段睡眠明细，导入时按「整夜一个会话」记录；分期分钟数仍来自日汇总，图上时间条是单段。
- 手机没开「同步到云端」或刚产生的新数据可能拉不到。
