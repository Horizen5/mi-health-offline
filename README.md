# MiHealth Offline

轻量级 Windows 运动健康离线数据看板（非官方开源工具），百万级历史记录本地毫秒级掌控。

![最新版本](https://img.shields.io/github/v/release/Horizen5/mi-health-offline?label=%E6%9C%80%E6%96%B0%E7%89%88%E6%9C%AC&color=1d76db)
![下载量](https://img.shields.io/github/downloads/Horizen5/mi-health-offline/total?label=%E4%B8%8B%E8%BD%BD%E9%87%8F&color=4c1)
![License](https://img.shields.io/github/license/Horizen5/mi-health-offline?label=License&color=2ea44f)
![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)
![Windows](https://img.shields.io/badge/Windows-10%20%7C%2011-0078D4?logo=windows&logoColor=white)

## 📥 下载与快速开始

⬇ **[MiHealthOffline_v0.2.6.exe](https://github.com/Horizen5/mi-health-offline/releases/download/v0.2.6/MiHealthOffline_v0.2.6.exe)** · 免安装，支持 Windows 10 / 11

下载后双击即可运行，不需要安装，不需要管理员权限，也不写注册表。
首次启动打开的是空看板，扫码登录一次后由应用把云端记录拉到本机，之后断网也能翻历史。
全部版本见 [Releases](https://github.com/Horizen5/mi-health-offline/releases)，详细变更见 [CHANGELOG.md](CHANGELOG.md)。

> **v0.2.6 更新摘要：** 修复睡眠/详情下钻并发重载时的 `RWMutex` 死锁与关闭数据库后的空指针 Panic；
> 修复过期重登扫码换票竞态、登录会话并发读写竞争及退出登录回写覆盖问题；
> 升级本地凭据为 Windows DPAPI 加密（兼容旧版配置平滑迁移），补充导出错误校验、CSV 公式注入与前端 DOM XSS 防护。

## ✨ 核心亮点

**本地优先，百万级记录秒开**
纯 Go + SQLite（`CGO_ENABLED=0`）单文件架构，230 万条以上的历史采样在本机做毫秒级查询，
翻查历史不再受手机端列表加载的拖累。启动时先渲染本地看板，云端校验与增量拉取都在后台跑。

**全景看板与卡片下钻**
步数、活动热量、距离、楼层、静息与动态心率、血氧、压力、睡眠分期、运动记录都在一屏内。
点任意指标卡片进入下钻页，能看当天 24 小时的时段分布，也能在日 / 周 / 月 / 年之间切换趋势，
图表支持滚轮缩放、拖动平移、双击复位。

**数据主权归自己：迁盘、合并、多格式导出**
数据库可以一键迁到 D 盘等自定义目录，升级版本后路径自动继承，不用重新配置；
支持多库无损去重合并、整库冷备份；导出提供 Excel 直接能打开的 CSV（UTF-8 BOM，防中文乱码）、
Markdown 分析报告与 JSON 原始数据包。

**无感启动验票与后台增量同步**
启动不做阻塞式网络请求，本地看板 0ms 打开。后台自动校验会话有效性并静默拉取最新记录，
只有真的写进新数据才提示；凭证过期时用不挡视线的轻提示提醒重新扫码，本地历史数据照常可看。

**深浅双色与宽屏自适应**
浅色 / 深色一键切换，多列布局随窗口宽度自适应。运行时文件全部收在
`%LocalAppData%\MiHealthOffline\` 一个目录里，桌面与系统目录零残留。

## 🖼️ 界面展示

![主数据看板（浅色模式）](docs/screenshots/01-dashboard-light.png)

浅色模式主看板：当日目标环形进度、关键指标卡、近 7 天与近 14 天趋势，顶栏一行放日期、主题与设置入口。

![深色模式数据看板](docs/screenshots/02-dashboard-dark.png)

深色模式，同一套数据换一套配色，夜里看图表不刺眼。

![指标详情下钻视图](docs/screenshots/03-detail-drilldown.png)

点「步数」进入的下钻页：当天 24 小时时段分布（每根柱是 30 分钟聚合）、峰值时段、当日概览与数据来源。

![设置中心与数据导出](docs/screenshots/04-settings-center.png)

设置中心：数据库存放位置与迁盘、整库备份与合并、按日期范围导出 CSV / Markdown / JSON。

> 截图里的账号昵称、头像与账号 ID 均为演示占位，不是真实用户信息。

## 🛡️ 合规声明与风险提示

**非官方与商标声明**
MiHealth Offline 是个人开源的第三方离线数据可视化与归档工具，与小米科技有限责任公司
（Xiaomi Corporation）及其旗下「小米运动健康」App 没有任何隶属、合作或官方授权关系。
文中提及的相关名称仅用于说明数据格式的兼容性，不构成任何形式的官方背书。
界面图标与品牌标识均为本项目原创绘制，不含任何厂商注册商标图案。

**隐私与零上传承诺**
本软件采用纯本地运行架构，不含遥测统计、埋点代码，也没有第三方中转服务器。
所有健康数据与加密后的会话凭据只保存在使用者自己的设备上
（`%LocalAppData%\MiHealthOffline\`），可随时导出，也可以直接删除整个目录彻底清除。

**接口变更与合规使用限制**
个人数据拉取依赖对现有数据格式的解析，若服务端调整接口或风控策略，同步功能可能随时失效，
这属于正常风险，不在作者的责任范围内。本工具仅限使用者本人对自有账号做低频个人数据备份，
严禁用于高频请求、自动化批量抓取，或任何侵犯他人隐私的用途。

**非医疗用途免责声明**
界面里的统计数字、趋势图表与参考区间只作个人日常运动与生活记录参考，
不构成医学诊断、治疗建议或临床依据。本软件按 MIT 协议「现状（AS-IS）」提供，
作者不对使用过程中的数据偏差、同步失效或任何衍生损失承担担保责任。

## 🗂️ 本地数据目录与源码编译

运行时文件集中在一个根目录，三个子目录各管一件事：

```
%LocalAppData%\MiHealthOffline\
├─ config\            账号凭据（加密）、头像缓存、界面设置
├─ data\              health.db 主库、synced_data 原始同步缓存
└─ webview2_cache\    WebView2 运行时缓存，可随时删除
```

想换盘就在设置里改数据库目录，迁移会自动校验完整性；认这个目录的其它工具也能直接读 `health.db`。

从源码编译（需要 Go 1.26+、Wails CLI 2.10.1、WebView2 运行时）：

```
wails build -clean -ldflags="-s -w"
```

产物在 `build/bin/MiHealthOffline_v0.2.6.exe`，单文件约 20 MB，已包含图标、字体与 SQLite 驱动，
`CGO_ENABLED=0`，不依赖任何本地 C 库。

界面图标由 `scripts/gen_icons.py` 用几何图元生成（需要 Pillow），截图脚本是 `scripts/shoot.mjs`。

## License

[MIT](LICENSE) © 2026 Horizen5
