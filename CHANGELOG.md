# 更新日志（Changelog）

## v0.2.6（2026-12-12）

### 稳定性与并发修复
- **修复数据库查询死锁**：拆解 `SeriesSleep` 与 `MetricDetail`（`sleepDetail`、`dailyMetricDetail`、`vitalMetricDetail`）内部对 `Store.lease()` 的嵌套调用，消除并发查询与 `Reload`/`Shutdown` 抢锁时的 `sync.RWMutex` 死锁风险。
- **修复关闭数据库后的空指针 Panic**：`Health`、`CalendarDates`、`Overview`、`Series*`、`DailyGoals`、`SportRecords`、`SportTypes` 及详情页查询在 `Store.Shutdown()` 置空阶段统一做 `nil` 防护，迁盘过程中不再触发空指针异常。
- **修复过期重登扫码换票竞态**：`CheckLoginStatus` 在并发轮询撞上正在换票（`exchanging`）时不再误判成功，且 `statusOfSession` 会核查 `expired` 状态；前端在换票失败时清空二维码缓存时间并支持等待状态显示。
- **修复会话凭据并发竞争**：为 `Session` 引入线程安全快照（`snapshot()`），保证 `Session.Post` 同一轮请求加解密使用一致的 `Ssecurity` 密钥，并与 `Refresh` / `SaveConfigEx` 互斥同步。
- **消除启动期 SQLite 写锁争抢与重复迁移**：`repairLegacyDates` 改为等待历史底座合并 `ensureHistory` 完成后串行执行；`pathx.Migrate` 生效 `Settings.Migrated` 标记，避免每次启动重复扫盘。
- **修复配置文件并发读写与注销覆盖**：`SaveConfigEx`、`SaveProfile`、`SetExpiredReason`、`RemoveConfig` 使用全局互斥锁与唯一临时文件原子替换；同步结束前校验当前会话未注销，避免覆盖已退出登录状态。

### 安全性加固
- **凭据存储升级为 Windows DPAPI**：新写入的 `sync_config.json` 凭据段采用 `CryptProtectData`（`dpapi:` 前缀）绑定当前 Windows 用户，同时保持对旧版配置的无感向后兼容解密。
- **前端 DOM XSS 防护**：`frontend/dist/app.js` 对运动类型名、数据源设备名、错误提示与下拉日期等动态文本统一进行 HTML 转义（`esc()`）。
- **CSV 公式注入防护与导出可靠性修复**：`csvCell` 对以 `=`、`+`、`@`、`\t`、`\r` 及非数值 `-` 开头的文本添加前置单引号转义；`exportCSVZip` 改为写 `.tmp` 原子落盘并严格校验所有写入、扫描与压缩包关闭错误。
- **`--serve` HTTP 服务加固**：`/api/sync` 限制仅接受 `POST` 请求防止跨站触发，并设置 `ReadHeaderTimeout` / `WriteTimeout` / `IdleTimeout`；外部库探测（`localdb.go`）使用标准 SQLite 双引号标识符转义。

### 体验与细节修复
- 修复空库迁盘提示、取消/同目录迁盘误报成功以及迁盘后遗留 `-wal`/`-shm` 伴随文件清理问题。
- 修复 `cli.go` 无窗口同步的 `StartTS` 时间单位、过期前置拦截及同步后配置回写。
- 修复 `workouts.json` 与历史底座带设备 `sid` 的运动记录重复入库问题，以及无效切片虚增写入计数问题。
- 修复详情页切换主题后未重绘详情图表、无效 `?date=` 参数渲染 `NaN`、空库误弹窗提示及「今天」按钮跳转逻辑。

---

## v0.2.5

- 英文品牌名重构为 **MiHealth Offline**，公开版界面图标全部替换为原创几何图形。
- 修复扫码登录后状态不刷新（状态点卡在过期、弹窗不关）与「刷新二维码」弹窗跳动问题。
- 支持本地百万级数据秒开、卡片下钻分析、自定义数据目录迁盘、整库备份合并及多格式导出。
