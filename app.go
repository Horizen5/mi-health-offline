package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"
	"syncapp/internal/pathx"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// LogEntry 一条界面日志。
type LogEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// AppStatus 应用整体状态（顶栏账号胶囊用）。
type AppStatus struct {
	LoggedIn   bool   `json:"logged_in"`
	Expired    bool   `json:"expired"`
	UserID     string `json:"user_id"`
	Region     string `json:"region"`
	SavedAt    string `json:"saved_at"`
	ExeDir     string `json:"exe_dir"`
	DataDir    string `json:"data_dir"`
	ConfigPath string `json:"config_path"`
	DBPath     string `json:"db_path"`
	DBRows     int64  `json:"db_rows"`
	Syncing    bool   `json:"syncing"`
	LastSync   string `json:"last_sync"`
	Version    string `json:"version"`
}

// QRInfo 二维码信息。
type QRInfo struct {
	Image     string `json:"image"`
	LoginURL  string `json:"login_url"`
	ExpiresIn int    `json:"expires_in"`
}

// SyncState 后台同步状态：弹窗关了以后，顶栏胶囊靠它显示进度。
type SyncState struct {
	Running    bool     `json:"running"`
	Percent    int      `json:"percent"`
	Stage      string   `json:"stage"`
	OK         bool     `json:"ok"`
	Err        string   `json:"err"`
	Days       int      `json:"days"`
	Increment  bool     `json:"increment"`
	Truncated  []string `json:"truncated"`
	StartedAt  string   `json:"started_at"`
	LastSync   string   `json:"last_sync"`
	Imported   bool     `json:"imported"`    // 本轮是否真的写入了新记录
	NewRecords int64    `json:"new_records"` // 新写入的记录条数
}

// LoginState 扫码状态。
type LoginState struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	UserID   string `json:"user_id"`
	LoggedIn bool   `json:"logged_in"`
	LoginURL string `json:"login_url"`
}

// UserProfile 账号资料，供左下角账号栏与弹窗渲染。
// Avatar 是 data:image/jpeg;base64,... —— WebView2 里别拿本地文件路径直接给 img。
type UserProfile struct {
	LoggedIn  bool   `json:"logged_in"`
	UserID    string `json:"user_id"`
	Nickname  string `json:"nickname"`
	Avatar    string `json:"avatar"`
	AvatarURL string `json:"avatar_url"`
	Source    string `json:"source"` // online / cache / localdb / none
	HasAvatar bool   `json:"has_avatar"`
}

type App struct {
	ctx context.Context

	store *dash.Store
	api   *dash.API

	storeOnce  sync.Once
	mu         sync.Mutex
	qr         *mifit.QRLoginSession
	sess       *mifit.Session
	cfg        *mifit.StoredConfig
	syncing    bool
	state      SyncState
	exchanging bool
	lastSync   string
	imported   dash.ImportResult
	profile    UserProfile
	logs       []LogEntry
	migrated   pathx.Migrated
	expired    bool // 账号已过期（code=70016），需要重新扫码

	// 启动自检只跑一次：延迟 1 秒在后台验票，必要时静默续期并增量同步一次。
	autoOnce sync.Once

	// 同步互斥锁：同一时刻只允许一个同步任务，重复触发直接忽略。
	syncMu sync.Mutex

	// 历史底座合并只跑一次，同步导入前要等它结束（否则会跟写入抢库锁）
	histOnce sync.Once
	histCh   chan struct{}
}

func NewApp() *App {
	a := &App{logs: make([]LogEntry, 0, 256), histCh: make(chan struct{})}

	// 1) 统一目录 + 从旧位置找回登录态/头像/主库，并清理桌面残留。
	//    必须排在打开数据库之前：桌面那份 health.db 要被删掉，得先搬走再删。
	if err := pathx.Ensure(); err != nil {
		a.log("warn", "创建数据目录失败：%v", err)
	}
	mig := pathx.Migrate(a.log)
	a.migrated = mig

	// 2) 上次同步落盘的时段切片先补进库：那份 JSON 只覆盖最近一次同步窗口，
	//    攒进 step_slices 之后，日视图的 00:00~24:00 分布不会随下次同步消失。
	//    必须在打开只读连接之前做完，否则写入会被 query_only 挡住。
	if n, err := dash.IngestSlices(mifit.DataDir(), mifit.DBPath()); err != nil {
		a.log("warn", "写入步数时段切片失败：%v", err)
	} else if n > 0 {
		a.log("info", "已写入 %d 条步数 / 热量时段切片", n)
	}

	// 3) 数据层必须在窗口加载页面之前就绪：Wails 的 OnStartup 与前端首个请求存在竞争，
	// 放到构造函数里同步打开，避免看板首个 /api/health 打到空指针。
	a.ensureStore()
	return a
}

// ensureStore 幂等地打开看板库与 API。
func (a *App) ensureStore() {
	a.storeOnce.Do(func() { a.openStore() })
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	debugWrite("BIND startup, root=" + pathx.Root())

	a.ensureStore()
	a.log("info", "程序已启动 v%s，数据根目录：%s", appVersion, pathx.Root())
	if m := a.migrated; m.ConfigFrom != "" || m.DBFrom != "" || len(m.Removed) > 0 {
		a.log("ok", "已完成旧数据迁移：登录态 %s / 主库 %s / 清理桌面 %d 项",
			yesNo(m.ConfigFrom != ""), yesNo(m.DBFrom != ""), len(m.Removed))
	}

	// 历史底座合并放到后台：clean_health.db 有 298 MB / 227 万条采样，
	// 同步做会卡住首屏。合并完 Reload 一次并广播，前端自己刷新出 1900+ 天。
	go a.ensureHistory()

	// 已有同步导入库则直接用；否则回落到离线看板库
	if a.store != nil && !a.store.Empty() {
		a.log("ok", "看板数据源：%s", a.store.Path())
	} else {
		a.log("warn", "尚未导入任何本地数据，看板将显示空态；可在左下角登录并同步")
	}

	// 清掉历史遗留的 1970 脏数据（时间戳单位错误那批），再用本地 synced_data 补回正确值。
	// 等 ensureHistory() 结束后再串行执行，避免启动期双事务争抢 SQLite 写锁。
	go func() {
		a.waitHistory()
		a.repairLegacyDates()
	}()

	sess, cfg, err := mifit.LoadConfig()
	if err != nil {
		if os.IsNotExist(err) {
			a.log("info", "未发现本地登录态，点击左下角账号栏即可扫码登录")
		} else {
			a.log("warn", "读取本地登录态失败：%v", err)
		}
		return
	}
	a.mu.Lock()
	a.sess = sess
	a.cfg = cfg
	a.expired = cfg != nil && cfg.Expired
	a.mu.Unlock()
	a.log("ok", "已加载本地登录态（账号 %s，保存于 %s），无需重新扫码", cfg.UserID, cfg.SavedAt)

	// 本地记录就是「已过期」：不必再联网验票，直接切扫码视图并提示
	if a.expired {
		a.log("warn", "本地登录态标记为已过期，需要重新扫码")
		a.emitExpired("上次登录已过期，等待重新扫码")
	} else {
		// 延迟 1 秒在后台静默验票：先渲染本地数据，不阻塞首屏。
		go a.startupAuthCheck()
	}

	// 先把本地缓存的昵称/头像顶上，界面秒出；再去云端刷一遍（失败就保持缓存）
	a.applyCachedProfile(cfg)
	go a.refreshProfile(sess)

	if ms, err := readManifest(); err == nil {
		a.lastSync = ms.SyncedAt
		a.log("info", "上次同步时间：%s", ms.SyncedAt)
	}
}

// ------------------------------------------------------------ 账号过期状态

// markExpired 把账号标记为「已过期」并持久化，随后通知前端把状态点切成橙红色。
// 凭据本身保留（用户可能只是暂时不想重扫），但界面会切回扫码视图。
func (a *App) markExpired(reason string) {
	a.mu.Lock()
	first := !a.expired
	a.expired = true
	a.mu.Unlock()

	if err := mifit.SetExpiredReason(true, reason); err != nil {
		a.log("warn", "写入账号过期状态失败：%v", err)
	}
	if first {
		a.log("warn", "账号登录已过期（code=70016）：%s，需要重新扫码", reason)
	}
	a.emitExpired(reason)
}

// clearExpired 验票通过或重新登录后清掉过期标记。
func (a *App) clearExpired() {
	a.mu.Lock()
	was := a.expired
	a.expired = false
	a.mu.Unlock()
	if !was {
		return
	}
	if err := mifit.SetExpiredReason(false, ""); err != nil {
		a.log("warn", "清除账号过期状态失败：%v", err)
	}
	a.log("ok", "账号状态已恢复正常")
}

// emitExpired 向前端广播「账号已过期」，由它弹出非阻塞提示条。
func (a *App) emitExpired(reason string) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:auth-expired", map[string]any{
			"reason":  reason,
			"message": "账号登录已过期，无法拉取最新数据",
		})
	}
}

// startupAuthCheck 启动后的静默自检：延迟 1 秒再跑，保证首屏先渲染出来。
// 整个进程只执行一次。
func (a *App) startupAuthCheck() {
	time.Sleep(time.Second)
	a.autoOnce.Do(a.runStartupAuthCheck)
}

// runStartupAuthCheck 验票 → 必要时静默续期 → 自动增量同步一次。
//
// 三种结局必须分清：
//   - 没有本地账号配置：保持未登录，不打扰用户
//   - 票据有效：后台跑一次增量同步，有新数据才提示并刷新
//   - code=70016：标记过期并提示重新扫码
//   - 网络异常：保留本地登录态，只在日志里记一笔离线
func (a *App) runStartupAuthCheck() {
	a.mu.Lock()
	sess := a.sess
	expired := a.expired
	a.mu.Unlock()

	if sess == nil {
		a.log("info", "启动自检：本地没有账号配置，保持未登录状态")
		return
	}
	if expired {
		a.log("warn", "启动自检：本地账号已标记为过期，等待重新扫码")
		a.emitExpired("本地记录显示上次登录已过期")
		return
	}

	a.log("info", "启动自检：正在静默校验登录票据…")
	err := sess.ValidateTicket()
	switch {
	case err == nil:
		a.clearExpired()
		a.log("ok", "启动自检：登录票据有效")
		go a.autoIncrementalSync("启动自检")
	case mifit.IsAuthExpired(err):
		a.markExpired("启动验票返回 70016")
	default:
		// 断网 / 超时 / 服务异常：一律不动本地登录态
		a.log("warn", "启动自检：无法连接云端（%v），保留本地登录态，可稍后手动同步", err)
	}
}

// autoIncrementalSync 后台增量同步一次：从本地水位线回退 24h 拉到当前时刻。
// 只有真的写入了新记录才通知前端弹提示并刷新，0 新数据就静默收尾。
// reason 只影响日志措辞与前端提示：启动自检与登录成功走的是同一条增量同步。
func (a *App) autoIncrementalSync(reason string) {
	if reason == "" {
		reason = "启动自检"
	}
	a.log("info", "%s通过，开始后台增量同步一次…", reason)
	res, err := a.SyncHealthData(0)
	if err != nil {
		if errors.Is(err, errSyncRunning) {
			a.log("info", "已有同步任务在运行，跳过本次%s自动同步", reason)
			return
		}
		a.log("warn", "%s自动同步失败：%v", reason, err)
		return
	}
	if res.StartedAt == "" {
		// 已经有同步在跑（被互斥锁挡下），不重复触发
		a.log("info", "已有同步任务在运行，跳过本次%s自动同步", reason)
		return
	}
	st := a.SyncState()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:auto-sync", map[string]any{
			"reason":    reason,
			"updated":   st.Imported,
			"records":   st.NewRecords,
			"files":     len(res.Files),
			"last_sync": st.LastSync,
		})
	}
	if st.Imported {
		a.log("ok", "%s自动同步完成：新增 %d 条记录，看板已刷新", reason, st.NewRecords)
	} else {
		a.log("info", "%s自动同步完成：没有新数据，界面保持原样", reason)
	}
}

// ensureHistory 把历史底座并进主库，随后重开看板库。
// 只跑一次；同步导入前会等它结束（见 waitHistory）。
func (a *App) ensureHistory() {
	a.histOnce.Do(func() {
		defer close(a.histCh)
		target := mifit.DBPath()
		a.log("info", "正在检查历史数据底座（%s）…", target)
		res, err := dash.EnsureHistory(pathx.ExeDir(), target)
		if err != nil {
			a.log("warn", "历史底座合并失败：%v（看板只显示已同步的日期）", err)
			return
		}
		switch res.Action {
		case "none":
			a.log("info", "未找到历史底座库，跳过合并")
			return
		case "skipped":
			a.log("ok", "历史数据已在主库中：%d 天，无需合并", res.Days)
			return
		case "copied":
			a.log("ok", "已复制历史底座为主库：%d 天（源 %s）", res.Days, res.Source)
		case "merged":
			a.log("ok", "历史底座已合并：新增日汇总 %d / 采样 %d / 睡眠 %d / 运动 %d，共 %d 天",
				res.Inserted["daily_summary"], res.Inserted["vital_samples"],
				res.Inserted["sleep_stages"], res.Inserted["workout_records"], res.Days)
		}
		a.mu.Lock()
		st := a.store
		a.mu.Unlock()
		if st != nil {
			if err := st.Reload(target); err != nil {
				a.log("warn", "合并后重新加载看板库失败：%v", err)
				return
			}
			a.log("ok", "日期索引已刷新，可用日期 %d 个", len(st.Dates()))
		}
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "app:data-updated", map[string]any{"reason": "history"})
		}
	})
}

// waitHistory 同步导入前等历史合并收尾，最多 3 分钟。
func (a *App) waitHistory() {
	select {
	case <-a.histCh:
	case <-time.After(3 * time.Minute):
		a.log("warn", "等待历史合并超时，直接写入看板库")
	}
}

// repairLegacyDates 启动时清掉 date < 2015-01-01 的异常记录，并在后台把
// synced_data/*.json 重新导入一次，让这些天的数据用正确的时间戳补回来。
func (a *App) repairLegacyDates() {
	dbPath := mifit.DBPath()
	purged, err := dash.CleanupDB(dbPath)
	if err != nil {
		a.log("warn", "清理历史脏数据失败：%v", err)
		return
	}
	total := purged["daily_summary"] + purged["vital_samples"] + purged["sleep_stages"] + purged["workout_records"]
	if total == 0 {
		return
	}
	a.log("ok", "已清理 %d 条 1970 异常记录（采样 %d / 日汇总 %d / 睡眠 %d / 运动 %d）",
		total, purged["vital_samples"], purged["daily_summary"], purged["sleep_stages"], purged["workout_records"])

	if st := a.store; st != nil {
		st.RefreshMeta()
	}
	// 补数据：只在本地已有同步结果时做，且不阻塞窗口显示
	go func() {
		if _, err := os.Stat(filepath.Join(mifit.DataDir(), "manifest.json")); err != nil {
			return
		}
		a.waitHistory()
		imp, err := dash.ImportSynced(mifit.DataDir(), dbPath)
		if err != nil {
			a.log("warn", "修复历史数据失败：%v", err)
			return
		}
		a.log("ok", "已按正确时间戳回填：日汇总 %d / 采样 %d / 睡眠 %d / 运动 %d",
			imp.Daily, imp.Vital, imp.Sleep, imp.Workouts)
		a.mu.Lock()
		st := a.store
		a.mu.Unlock()
		if st != nil {
			if err := st.Reload(dbPath); err != nil {
				a.log("warn", "重新加载看板库失败：%v", err)
				return
			}
		}
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "app:data-updated", map[string]any{
				"daily": imp.Daily, "vital": imp.Vital, "sleep": imp.Sleep, "workouts": imp.Workouts,
				"reason": "repair",
			})
		}
	}()
}

// openStore 打开看板库并挂上 API。
func (a *App) openStore() { a.openStoreAt(mifit.DBPath()) }

// openStoreAt 在指定路径打开看板库（迁移目录后要换路径重开）。
func (a *App) openStoreAt(path string) {
	st, err := dash.Open(path)
	if err != nil {
		a.log("warn", "打开看板数据库失败（按空态处理）：%v", err)
		st, _ = dash.Open("")
	}
	a.mu.Lock()
	old := a.store
	a.store = st
	a.mu.Unlock()
	if old != nil && old != st {
		old.Shutdown()
	}

	a.api = &dash.API{Store: st, Hooks: dash.Hooks{
		LoginStatus: func() (string, string, bool) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.sess == nil {
				return "", "", false
			}
			saved := ""
			if a.cfg != nil {
				saved = a.cfg.SavedAt
			}
			return a.sess.UserID, saved, true
		},
		SyncRunning: func() bool {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.syncing
		},
		TriggerSync: func(days int) (map[string]any, error) {
			// days <= 0 走增量水位线，与界面「增量同步」同一个口径
			res, err := a.SyncHealthData(days)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "counts": res.Counts}, nil
		},
	}}
}

// reloadStore 从磁盘重开当前库（导入 / 合并 / 迁移之后调用）。
func (a *App) reloadStore() {
	path := mifit.DBPath()
	a.mu.Lock()
	st := a.store
	a.mu.Unlock()
	if st == nil {
		a.openStoreAt(path)
		return
	}
	if err := st.Reload(path); err != nil {
		a.log("warn", "重新加载看板库失败：%v", err)
	}
}

// closeStore 放掉只读连接（迁移文件之前必须先放）。
func (a *App) closeStore() {
	a.mu.Lock()
	st := a.store
	a.store = nil
	a.mu.Unlock()
	if st != nil {
		st.Shutdown()
	}
}

func (a *App) emitDataUpdated(reason string) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:data-updated", map[string]any{"reason": reason})
	}
}

// Middleware 供 Wails AssetServer 使用：/api/* 走内置看板接口。
func (a *App) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.ensureStore()
		if a.api != nil && a.api.Handle(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) log(level, format string, args ...any) {
	entry := LogEntry{
		Time:  time.Now().Format("15:04:05"),
		Level: level,
		Text:  fmt.Sprintf(format, args...),
	}
	a.mu.Lock()
	a.logs = append(a.logs, entry)
	if len(a.logs) > 400 {
		a.logs = a.logs[len(a.logs)-400:]
	}
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:log", entry)
	}
}

// GetLogs 返回当前日志（前端初始化时补齐历史）。
func (a *App) GetLogs() []LogEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]LogEntry, len(a.logs))
	copy(out, a.logs)
	return out
}

// AppStatus 返回当前状态。
func (a *App) AppStatus() AppStatus {
	a.ensureStore()
	a.mu.Lock()
	sess := a.sess
	cfg := a.cfg
	syncing := a.syncing
	last := a.lastSync
	st := a.store
	expired := a.expired
	a.mu.Unlock()

	out := AppStatus{
		ExeDir:     pathx.ExeDir(),
		DataDir:    pathx.Root(),
		ConfigPath: mifit.ConfigPath(),
		Syncing:    syncing,
		LastSync:   last,
		Version:    appVersion,
		Expired:    expired,
	}
	if sess != nil {
		out.LoggedIn = true
		out.UserID = sess.UserID
		out.Region = sess.Region
	}
	if cfg != nil {
		out.SavedAt = cfg.SavedAt
		if out.UserID == "" {
			out.UserID = cfg.UserID
		}
	}
	if st != nil {
		out.DBPath = st.Path()
		// 只读缓存的计数，绝不在这里触发全表扫描（左下角状态栏每秒都要读）
		out.DBRows = st.RowCount()
	}
	return out
}

// GetUserProfile 返回账号昵称与本地头像的 data URI。
// 头像走 base64 而不是文件路径：WebView2 会拦本地文件引用。
func (a *App) GetUserProfile() UserProfile {
	a.mu.Lock()
	p := a.profile
	sess := a.sess
	cfg := a.cfg
	a.mu.Unlock()

	if sess == nil {
		return UserProfile{LoggedIn: false}
	}
	p.LoggedIn = true
	if p.UserID == "" {
		p.UserID = sess.UserID
	}
	if p.Nickname == "" && cfg != nil {
		p.Nickname = cfg.Nickname
		p.AvatarURL = cfg.AvatarURL
	}
	if !p.HasAvatar {
		if uri, err := mifit.AvatarDataURI(); err == nil {
			p.Avatar = uri
			p.HasAvatar = true
			if p.Source == "" {
				p.Source = "cache"
			}
		}
	}
	return p
}

// applyCachedProfile 用配置文件与本地头像文件填内存，完全不联网。
func (a *App) applyCachedProfile(cfg *mifit.StoredConfig) {
	p := UserProfile{LoggedIn: true}
	if cfg != nil {
		p.UserID = cfg.UserID
		p.Nickname = cfg.Nickname
		p.AvatarURL = cfg.AvatarURL
	}
	if uri, err := mifit.AvatarDataURI(); err == nil {
		p.Avatar = uri
		p.HasAvatar = true
	}
	if p.Nickname != "" || p.HasAvatar {
		p.Source = "cache"
	}
	a.mu.Lock()
	a.profile = p
	a.mu.Unlock()
	if p.Nickname != "" || p.HasAvatar {
		a.log("ok", "已读取本地账号资料：%s%s", maskNick(p.Nickname), avatarMark(p.HasAvatar))
	}
	a.emitProfile()
}

func avatarMark(has bool) string {
	if has {
		return "（含本地头像）"
	}
	return "（暂无头像缓存）"
}

func maskNick(nick string) string {
	if nick == "" {
		return "(未取到昵称)"
	}
	return nick
}

func (a *App) emitProfile() {
	a.mu.Lock()
	p := a.profile
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:profile", p)
	}
}

// refreshProfile 在线拉昵称 + 头像；失败则退回历史库扫描，再不行就保持缓存。
func (a *App) refreshProfile(sess *mifit.Session) {
	if sess == nil {
		return
	}
	uid := sess.UserID

	nick, icon, err := mifit.FetchUsersCard(uid)
	if err != nil || (nick == "" && icon == "") {
		if err != nil {
			a.log("warn", "拉取账号资料失败：%v", err)
		} else {
			a.log("warn", "账号资料里没有昵称/头像字段")
		}
		a.mu.Lock()
		hasLocal := a.profile.Nickname != "" || a.profile.HasAvatar
		a.mu.Unlock()
		if !hasLocal {
			a.profileFromLocalDB(uid)
		}
		return
	}

	p := UserProfile{LoggedIn: true, UserID: uid, Nickname: nick, AvatarURL: icon, Source: "online"}
	if icon != "" {
		if n, derr := mifit.DownloadAvatar(icon); derr != nil {
			a.log("warn", "头像下载失败：%v", derr)
		} else {
			a.log("info", "头像已缓存到本地（%d KB）", n/1024)
		}
	}
	if uri, aerr := mifit.AvatarDataURI(); aerr == nil {
		p.Avatar = uri
		p.HasAvatar = true
	}
	a.mu.Lock()
	a.profile = p
	a.mu.Unlock()
	if serr := mifit.SaveProfile(uid, nick, icon); serr != nil {
		a.log("warn", "昵称写入配置失败：%v", serr)
	}
	a.log("ok", "账号资料已更新：%s%s", nick, avatarMark(p.HasAvatar))
	a.emitProfile()
}

// profileFromLocalDB 断网兜底：翻历史导出库里的用户资料表。
func (a *App) profileFromLocalDB(uid string) {
	nick, icon, where := mifit.ScanLocalProfile()
	if nick == "" && icon == "" {
		a.log("info", "历史库里也没有账号资料，界面先显示默认人形头像")
		return
	}
	p := UserProfile{LoggedIn: true, UserID: uid, Nickname: nick, AvatarURL: icon, Source: "localdb"}
	if icon != "" {
		if _, derr := mifit.DownloadAvatar(icon); derr != nil {
			a.log("warn", "历史头像地址下载失败（离线属正常）：%v", derr)
		}
	}
	if uri, aerr := mifit.AvatarDataURI(); aerr == nil {
		p.Avatar = uri
		p.HasAvatar = true
	}
	a.mu.Lock()
	a.profile = p
	a.mu.Unlock()
	_ = mifit.SaveProfile(uid, nick, icon)
	a.log("ok", "已从历史库（%s）恢复账号资料：%s", where, maskNick(nick))
	a.emitProfile()
}

// GetLoginQRCode 生成新的扫码登录二维码。
func (a *App) GetLoginQRCode() (QRInfo, error) {
	a.mu.Lock()
	if a.qr != nil {
		a.qr.Stop()
		a.qr = nil
	}
	a.mu.Unlock()

	a.log("info", "正在向账号服务申请登录二维码…")
	qr, err := mifit.StartQRLogin("cn")
	if err != nil {
		a.log("error", "获取二维码失败：%v", err)
		return QRInfo{}, err
	}
	a.mu.Lock()
	a.qr = qr
	a.mu.Unlock()
	a.log("ok", "二维码已生成，请用官方运动健康 App 扫码")

	return QRInfo{
		Image:     qr.PNGDataURI(),
		LoginURL:  func() string { _, _, _, u := qr.State(); return u }(),
		ExpiresIn: 300,
	}, nil
}

// CheckLoginStatus 查询扫码状态；确认后立即换取登录态并落盘。
func (a *App) CheckLoginStatus() (LoginState, error) {
	a.mu.Lock()
	qr := a.qr
	// 只有「在线且未过期」的会话才允许直接返回已登录。
	// 旧实现只看 sess != nil：本地留着一份已判死的凭证时，扫码确认后
	// 这里会立刻短路成「已登录」，换票根本没跑，前端却以为登录成功 ——
	// 于是胶囊一直挂橙色、弹窗不关、紧接着的同步又被后端挡下报红字。
	already := a.sess != nil && !a.expired
	a.mu.Unlock()

	if already {
		return a.statusOfSession(), nil
	}
	if qr == nil {
		return LoginState{Status: "none", Message: "尚未生成二维码"}, nil
	}

	status, msg, uid, loginURL := qr.State()
	out := LoginState{Status: string(status), Message: msg, LoginURL: loginURL}

	switch status {
	case mifit.QRConfirmed:
		inProg, err := a.finishLogin(qr)
		if err != nil {
			out.Status = "failed"
			out.Message = err.Error()
			return out, nil
		}
		if inProg {
			out.Status = "exchanging"
			out.Message = "手机端已确认，正在换取登录态…"
			return out, nil
		}
		out = a.statusOfSession()
		out.Message = "登录成功，登录态已保存"
	case mifit.QRExpired:
		out.Message = "二维码已过期，请点击「刷新二维码」"
	case mifit.QRFailed:
		out.Message = "扫码登录失败，请重试"
	default:
		if uid != "" {
			out.UserID = uid
		}
	}
	return out, nil
}

func (a *App) statusOfSession() LoginState {
	a.mu.Lock()
	sess := a.sess
	expired := a.expired
	a.mu.Unlock()
	if sess == nil {
		return LoginState{Status: "none", Message: "未登录"}
	}
	if expired {
		return LoginState{
			Status:   "expired",
			Message:  "账号登录已过期，请重新扫码",
			UserID:   sess.UserID,
			LoggedIn: false,
		}
	}
	return LoginState{
		Status:   "logged_in",
		Message:  "已登录",
		UserID:   sess.UserID,
		LoggedIn: true,
	}
}

// finishLogin 用扫码得到的 passToken 换取 serviceToken 并保存配置。
// 返回 (inProgress, err)：若已有并发换票在执行则返回 (true, nil)，避免误判为成功。
func (a *App) finishLogin(qr *mifit.QRLoginSession) (bool, error) {
	a.mu.Lock()
	if a.exchanging {
		a.mu.Unlock()
		return true, nil
	}
	a.exchanging = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.exchanging = false
		a.mu.Unlock()
	}()

	uid, cuserID, token, ok := qr.Credentials()
	if !ok {
		return false, fmt.Errorf("扫码结果缺少必要凭据（userId/passToken 为空），无法换票")
	}
	a.log("info", "手机端已确认（账号 %s），正在换取云端登录态…", uid)

	sess, err := mifit.ExchangeCredentials(uid, cuserID, token, "cn")
	if err != nil {
		// 真实失败原因原样透出：错误文本里已经有失败阶段、HTTP 状态码、
		// 小米返回的 code 与 desc。这里绝不再往上糊一句笼统的「登录已过期」。
		a.log("error", "换取登录态失败：%v", err)
		return false, err
	}

	cfg, perr := a.commitLogin(sess)
	if perr != nil {
		// 磁盘写失败不影响本次运行（内存态已经翻正），但要如实记下来
		a.log("error", "登录态写入磁盘失败：%v", perr)
	} else {
		a.log("ok", "登录态已保存到 %s（过期标记已清除，账号 %s）", mifit.ConfigPath(), cfg.UserID)
	}

	qr.Stop()
	a.mu.Lock()
	a.qr = nil
	a.mu.Unlock()

	a.log("ok", "登录成功，账号 %s，登录态已恢复", sess.UserID)

	// 登录成功后立刻拉昵称与头像，界面不用等下一轮启动
	go a.refreshProfile(sess)

	// 通知前端：收掉过期红字与顶栏提示条、把胶囊切回正常、关掉扫码弹窗。
	// 前端凭这个事件复位 autoSynced，之后才不会再拦掉登录后的自动同步。
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:auth-ok", map[string]any{
			"user_id": sess.UserID,
			"message": "登录成功，正在同步最新数据",
		})
	}

	// 复用内存里刚拿到的 serviceToken 直接跑一次增量同步，
	// 不再靠前端延时猜时机（前端只负责把进度画出来）。
	go a.postLoginSync(sess)

	// 连通性探针放到后台：它要发一次真实请求，留在 IPC 里会让
	// CheckLoginStatus 迟迟不返回，前端轮询看起来像卡住。
	go func() {
		a.log("info", "正在校验云端连通性…")
		probe, perr2 := sess.FetchFitnessKey("steps", time.Now().AddDate(0, 0, -1).Unix(), time.Now().Unix(), nil)
		if perr2 != nil {
			a.log("warn", "云端校验未通过：%v", perr2)
			return
		}
		a.log("ok", "云端校验通过，最近一天步数记录 %d 条", len(probe))
	}()
	return false, nil
}

// commitLogin 在同一个临界区里把登录态翻正：内存会话、过期标记、
// 配置缓存三样一次改完，紧接着写盘（凭据密文 + expired=false + 清空 last_error）。
//
// 写盘放在锁内是刻意的：这段时间里不可能有别的 goroutine 读到「内存说已登录、
// 文件说已过期」的中间态。文件很小，写入是毫秒级，代价可以接受。
func (a *App) commitLogin(sess *mifit.Session) (*mifit.StoredConfig, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	cfg, err := mifit.SaveConfigEx(sess, "")
	a.sess = sess
	a.expired = false
	if cfg != nil {
		a.cfg = cfg
	} else {
		// 落盘失败时也要让内存里的配置对得上，别留着旧的 expired/int 字段
		a.cfg = &mifit.StoredConfig{
			Version: 1,
			UserID:  sess.UserID,
			Region:  sess.Region,
			SavedAt: time.Now().Format(time.RFC3339),
		}
	}
	return cfg, err
}

// postLoginSync 登录成功后的自动增量同步。等半秒让前端先把弹窗收掉，
// 免得「同步中 xx%」闪在一个正在关闭的窗口上。
func (a *App) postLoginSync(sess *mifit.Session) {
	time.Sleep(600 * time.Millisecond)
	a.mu.Lock()
	current := a.sess
	expired := a.expired
	a.mu.Unlock()
	if current != sess || expired {
		a.log("info", "登录态已被替换，跳过本次登录后同步")
		return
	}
	a.autoIncrementalSync("登录成功")
}

var errSyncRunning = errors.New("同步正在进行中")

// SyncHealthData 拉取最近 days 天的健康数据（阻塞版，供 /api/sync 与自检使用）。
func (a *App) SyncHealthData(days int) (mifit.SyncResult, error) {
	// 全局互斥：同一时刻只跑一个同步任务，避免重复触发。
	if !a.syncMu.TryLock() {
		a.log("info", "同步正在进行中，已忽略这次重复触发")
		return mifit.SyncResult{}, errSyncRunning
	}
	defer a.syncMu.Unlock()

	a.mu.Lock()
	if a.syncing {
		a.mu.Unlock()
		return mifit.SyncResult{}, fmt.Errorf("同步正在进行中")
	}
	sess := a.sess
	expired := a.expired
	a.mu.Unlock()
	if expired {
		return mifit.SyncResult{}, fmt.Errorf("账号登录已过期，请重新扫码")
	}
	if sess == nil {
		a.log("error", "尚未登录，无法同步")
		return mifit.SyncResult{}, fmt.Errorf("尚未登录，请先扫码登录")
	}
	a.mu.Lock()
	a.syncing = true
	a.state = SyncState{Running: true, Percent: 1, Stage: "正在启动同步…", Days: days,
		StartedAt: time.Now().Format(time.RFC3339), LastSync: a.lastSync}
	a.mu.Unlock()
	return a.runSync(sess, days)
}

// StartSyncAsync 启动后台同步并立刻返回：弹窗可以马上关掉，进度靠 SyncState 轮询。
func (a *App) StartSyncAsync(days int) (SyncState, error) {
	if days < 0 {
		days = 0
	}
	// 前端连点、后台自检与手动同步可能撞在一起：后端互斥锁在这里兜底。
	if !a.syncMu.TryLock() {
		a.mu.Lock()
		st := a.state
		a.mu.Unlock()
		a.log("info", "同步正在进行中，已忽略这次重复触发")
		return st, nil
	}

	a.mu.Lock()
	if a.syncing {
		st := a.state
		a.mu.Unlock()
		a.syncMu.Unlock()
		return st, nil
	}
	sess := a.sess
	expired := a.expired
	a.mu.Unlock()
	if expired {
		a.syncMu.Unlock()
		return SyncState{}, fmt.Errorf("账号登录已过期，请重新扫码")
	}
	if sess == nil {
		a.syncMu.Unlock()
		return SyncState{}, fmt.Errorf("尚未登录，请先扫码登录")
	}
	a.mu.Lock()
	a.syncing = true
	a.state = SyncState{Running: true, Percent: 1, Stage: "正在启动同步…", Days: days,
		StartedAt: time.Now().Format(time.RFC3339), LastSync: a.lastSync}
	st := a.state
	a.mu.Unlock()

	go func() {
		defer a.syncMu.Unlock()
		if _, err := a.runSync(sess, days); err != nil {
			a.log("error", "同步失败：%v", err)
		}
	}()
	return st, nil
}

// SyncState 当前后台同步状态（前端 600ms 轮询一次）。
func (a *App) SyncState() SyncState {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.state
	st.LastSync = a.lastSync
	return st
}

func (a *App) progress(pct int, stage string) {
	if pct < 1 {
		pct = 1
	}
	if pct > 99 {
		pct = 99
	}
	a.mu.Lock()
	a.state.Running = true
	a.state.Percent = pct
	a.state.Stage = stage
	st := a.state
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:sync-progress", st)
	}
}

// runSync 真正的同步执行体：拉取 → 落盘 → 导入 → 重载看板库 → 广播完成。
func (a *App) runSync(sess *mifit.Session, days int) (mifit.SyncResult, error) {
	defer func() {
		a.mu.Lock()
		a.syncing = false
		a.state.Running = false
		a.mu.Unlock()
	}()

	// 熔断：账号已过期就别发任何请求了。
	a.mu.Lock()
	expired := a.expired
	a.mu.Unlock()
	if expired {
		return mifit.SyncResult{}, fmt.Errorf("账号登录已过期，请重新扫码")
	}

	// Fail-Fast：同步第一步先验票 + 续期。续期返回 70016 就地终止整次同步，
	// 绝不能再往下请求步数、日汇总、运动记录，否则只会连续刷同一类错误。
	if err := sess.ValidateTicket(); err != nil {
		if mifit.IsAuthExpired(err) {
			a.markExpired("同步前验票返回 70016")
			return mifit.SyncResult{}, fmt.Errorf("账号登录已过期，请重新扫码")
		}
		if mifit.IsNetworkError(err) {
			a.log("warn", "同步前验票没能连上云端（%v），继续尝试拉取", err)
		} else {
			a.log("warn", "同步前验票返回异常（%v），继续尝试拉取", err)
		}
	} else {
		a.clearExpired()
	}

	// days <= 0 表示「增量同步」：本地最新时间戳减 24 小时重叠缓冲做起点。
	// 手环可能延迟几小时才上传，重叠一天能盖住这段延迟，又不必重拉整个窗口。
	opts := mifit.SyncOptions{Days: days}
	if days <= 0 {
		opts.Incremental = true
		if st := a.store; st != nil {
			if wm := st.Watermark(); wm > 0 {
				start := wm - 24*3600*1000
				opts.StartTS = start / 1000
				a.log("info", "增量同步：本地水位线 %s，回退 24h 从 %s 开始",
					time.UnixMilli(wm).Format("2006-01-02 15:04"),
					time.UnixMilli(start).Format("2006-01-02 15:04"))
			}
		}
		if opts.StartTS == 0 {
			opts.Days = 30
			a.log("info", "本地还没有水位线，增量按最近 30 天处理")
		}
	}
	if days > 0 {
		a.log("info", "开始同步最近 %d 天数据…", days)
	}
	res := mifit.RunSync(sess, opts, a.log, a.progress)

	a.mu.Lock()
	a.lastSync = res.FinishedAt
	stillLoggedIn := a.sess == sess && !a.expired
	a.mu.Unlock()

	if stillLoggedIn {
		if err := mifit.SaveConfig(sess, ""); err != nil {
			a.log("warn", "同步后更新登录态失败：%v", err)
		}
	}

	// 只有真的产出了数据文件才入库 + 刷新界面。0 个新文件说明这一轮什么也没拉到，
	// 再扫一遍旧切片既白费时间，还会让界面无意义地闪一下。
	if len(res.Files) == 0 {
		a.log("info", "本轮没有生成新的数据文件，跳过入库与界面刷新")
	} else {
		// 把刚落盘的 JSON 汇总进看板库，界面会立刻刷出真实数据
		a.progress(92, "正在写入看板数据库…")
		a.waitHistory()
		dbPath := mifit.DBPath()
		imp, err := dash.ImportSynced(mifit.DataDir(), dbPath)
		if err != nil {
			a.log("warn", "导入看板数据库失败：%v", err)
		} else {
			newRecords := int64(imp.Report + imp.Daily + imp.Vital + imp.Sleep + imp.Workouts)
			a.log("ok", "已导入看板库：官方日汇总 %d / 切片兜底 %d / 采样 %d / 睡眠 %d / 运动 %d",
				imp.Report, imp.Daily, imp.Vital, imp.Sleep, imp.Workouts)
			a.mu.Lock()
			a.imported = imp
			a.state.Imported = newRecords > 0
			a.state.NewRecords = newRecords
			st := a.store
			a.mu.Unlock()
			if st != nil {
				if err := st.Reload(dbPath); err != nil {
					a.log("warn", "重新加载看板库失败：%v", err)
				}
			}
			// 只有真的写进了新记录才广播刷新，避免界面无意义闪烁
			if newRecords > 0 && a.ctx != nil {
				runtime.EventsEmit(a.ctx, "app:data-updated", map[string]any{
					"daily": imp.Daily, "vital": imp.Vital, "sleep": imp.Sleep, "workouts": imp.Workouts,
				})
			}
		}
	}

	a.mu.Lock()
	a.state.Percent = 100
	a.state.Stage = "同步完成"
	a.state.OK = len(res.Errors) == 0
	a.state.Running = false
	a.state.Increment = res.Incremental
	a.state.Truncated = res.Truncated
	a.state.LastSync = res.FinishedAt
	st := a.state
	a.mu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:sync-done", st)
	}
	return res, nil
}

// Logout 清除本地登录态（已同步的数据保留）。
func (a *App) Logout() error {
	a.mu.Lock()
	if a.qr != nil {
		a.qr.Stop()
		a.qr = nil
	}
	a.sess = nil
	a.cfg = nil
	a.profile = UserProfile{}
	a.expired = false
	a.mu.Unlock()

	if err := mifit.RemoveConfig(); err != nil {
		a.log("warn", "删除配置文件失败：%v", err)
		return err
	}
	a.emitProfile()
	a.log("info", "已退出登录，本地凭据已删除（已同步的数据仍在）")
	return nil
}

// FrontendReady 由前端初始化完成后调用，用于确认界面与后端绑定已打通。
func (a *App) FrontendReady(info string) string {
	debugWrite("BIND FrontendReady: " + info)
	marker := filepath.Join(os.TempDir(), "mifit_ui_ready.txt")
	_ = os.WriteFile(marker, []byte(time.Now().Format(time.RFC3339)+"\n"+info), 0o644)
	return "ok"
}

// UIAutoTest 读取 exe 同级的 ui_autotest.flag，用于无人值守的界面自检：
// 存在该文件时前端会自动打开登录弹窗并生成二维码，然后把结果写进就绪标记。
func (a *App) UIAutoTest() bool {
	_, err := os.Stat(filepath.Join(mifit.AppDir(), "ui_autotest.flag"))
	return err == nil
}

// OpenDataDir 打开 synced_data 目录。
func (a *App) OpenDataDir() error {
	dir := mifit.DataDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return exec.Command("explorer", dir).Start()
}

// ReadManifest 返回最近一次同步的清单（供界面显示）。
func (a *App) ReadManifest() (mifit.Manifest, error) { return readManifest() }

func readManifest() (mifit.Manifest, error) {
	var man mifit.Manifest
	buf, err := os.ReadFile(filepath.Join(mifit.DataDir(), "manifest.json"))
	if err != nil {
		return man, err
	}
	if err := json.Unmarshal(buf, &man); err != nil {
		return man, err
	}
	return man, nil
}
