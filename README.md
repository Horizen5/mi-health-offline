# 小米运动健康 · 数据看板（Go + Wails）

Windows 桌面程序：主界面是完整的健康数据看板（步数/心率/血氧/睡眠/压力/运动），
账号胶囊在顶栏右侧，点开才出现扫码登录与同步弹窗。**打开即看板，不会用扫码页占屏**。

## 📥 下载

⬇ **[小米运动健康离线版 v0.2.5](https://github.com/Horizen5/mi-health-offline/releases/download/v0.2.5/MiHealthOffline_v0.2.5.exe)** · 20.88 MB · 支持 Windows 10 / 11

![最新版本](https://img.shields.io/github/v/release/Horizen5/mi-health-offline?label=%E6%9C%80%E6%96%B0%E7%89%88%E6%9C%AC&color=1d76db) ![下载量](https://img.shields.io/github/downloads/Horizen5/mi-health-offline/total?label=%E4%B8%8B%E8%BD%BD%E9%87%8F&color=4c1)

> **v0.2.5 更新说明：** 修复扫码登录后状态同步与增量拉取闭环，支持启动自动验票增量同步、自定义数据目录迁盘、整库备份合并及多格式数据导出。

单文件绿色版，无需安装：下载后双击即可运行，数据只保存在本机
`%LocalAppData%\MiHealthOffline\`。全部版本见 [Releases](https://github.com/Horizen5/mi-health-offline/releases)。

## 环境

- Go 1.23+（modernc.org/sqlite 需要 1.26 工具链时由 GOTOOLCHAIN 自动补）
- Wails CLI 2.10.1
- `CGO_ENABLED=0`、`GOPROXY=https://goproxy.cn,direct`
- 依赖 WebView2 运行时（Windows 11 自带）

## 构建

```
wails build -clean -ldflags="-s -w"
```

产物：`build/bin/小米运动健康离线版_<版本号>.exe`（单文件，约 20 MB，含中文字体、SQLite 驱动与图标）。

## 界面规范

- **弹窗两种形态**：未登录只有二维码卡片（圆角 + 柔和阴影）、状态胶囊「请使用小米运动健康 App 扫码」、
  次要的「刷新二维码」；已登录换成账号卡 + 分段式同步范围 + 居中橙色「立即同步」。
  弹窗内不出现任何路径/文件名/终端日志，底部只留一行提示与低调的「查看日志」折叠开关（默认收起）。
- **顶栏控件**（日期 / 今 / 日历 / 范围 / 主题 / 设置 / 账号胶囊）统一 36px 高、10px 圆角、1px 细边（`--ctl-bd`），
  原生 `select` 一律 `appearance:none` + 官方细线条箭头，绝不出现系统下拉外观。
- **图标语言**：主题切换用 1.75px 细描边单色线性图标（moon/sun 靠 `currentColor` 跟随主题），
  与日历按钮的官方线性图标同视觉重量；日/夜两版位图只在对应主题下渲染。
- 弹窗 logo 与品牌 logo 统一用 `assets/icons/mi_app_icon.png`（APK `res/bTA.webp` 512 缩放）。

## 核心功能

**设置中心**（顶栏齿轮）：自定义数据库存放路径，迁移时校验数据完整性并在后续升级中沿用；
整库备份、按日期与设备去重合并外部库；按自定义日期范围导出 CSV / Markdown / JSON。

**指标详情下钻**：点击目标环或关键指标卡进入详情，日 / 周 / 月 / 年粒度切换。
步数与热量的「日」视图展开为 00:00~24:00 的 30 分钟时段柱状图，
附当日概览和融合数据源说明；历史日期没有时段切片时给出明确提示。

**启动自动验票与增量同步**：启动后立即渲染本地数据，1 秒后在后台静默校验登录票据；
票据过期会用本地凭据静默续期一次，续期成功则自动跑一次增量同步（本地水位线回退 24 小时），
真的写进新记录才提示「已自动同步最新数据」并刷新看板，没新数据就静默收尾。
本地没有账号配置时保持未登录，不弹窗打扰。

**账号过期处理**：票据彻底失效时立刻把账号状态持久化为「已过期」，
顶栏状态点切成橙红并在下方弹出非阻塞提示条（可「重新扫码」，8 秒无操作自动收起）；
过期态下点「立即同步」直接回到扫码视图，不再发无效请求。
断网或超时只记日志，不会误判成过期。同步任务有全局互斥锁，
一轮没产出新数据文件时跳过入库与界面刷新，避免无意义闪烁。

**重新登录的收尾**：换票失败会报出具体阶段（serviceLogin / STS）、HTTP 状态码
与小米返回的 code 和描述，不会笼统显示「登录已过期」。换票成功时内存会话、
过期标记与 `sync_config.json` 在同一个临界区里一起翻正，随后关闭扫码弹窗、
状态点切回正常，并用刚拿到的 serviceToken 立刻跑一次增量同步。

## 结构

```
main.go               Wails 配置（窗口、资源服务、/api 中间件、--selftest / --serve）
app.go                绑定方法：登录、同步、状态、日志；数据层在构造期同步就绪
selftest.go           --selftest 无窗口自检（二维码 + 11 个看板接口）
serve.go              --serve 无窗口调试：内嵌前端 + /api 挂到本地端口，便于无头截图核验
internal/mifit/       云端账号与同步封装、凭据加密存储、数据清洗
internal/dash/        看板数据层
  store.go             SQLite 连接与空库建表、元信息与行数缓存、日历日期索引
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

## 账号与同步

点顶栏账号胶囊，用小米运动健康 App 扫码，选择同步范围后由应用拉取并清洗数据。
凭据加密后只存在本机配置目录，不随代码分发。协议实现集中在 `internal/mifit/`；
这里不展开接口地址、请求参数与签名细节。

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
go test ./internal/mifit   # 凭据加解密与解析的逐字节比对（RUN_LIVE=1 LIVE_UID=<id> 走联网用例）
go test ./internal/dash    # JSON 契约 + 导入链路
```

## 注意

- 云端接口为逆向所得，小米改版后可能失效；只读、低频，勿用于采集他人数据。
- 云端同步拿不到逐段睡眠明细，导入时按「整夜一个会话」记录；分期分钟数仍来自日汇总，图上时间条是单段。
- 手机没开「同步到云端」或刚产生的新数据可能拉不到。
