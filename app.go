package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// LogEntry 一条界面日志。
type LogEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// AppStatus 应用整体状态（左下角账号栏用）。
type AppStatus struct {
	LoggedIn   bool   `json:"logged_in"`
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

// SyncState 后台同步状态：弹窗关了以后，左下角账号栏靠它显示进度。
type SyncState struct {
	Running   bool   `json:"running"`
	Percent   int    `json:"percent"`
	Stage     string `json:"stage"`
	OK        bool   `json:"ok"`
	Err       string `json:"err"`
	Days      int    `json:"days"`
	StartedAt string `json:"started_at"`
	LastSync  string `json:"last_sync"`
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
}

func NewApp() *App {
	a := &App{logs: make([]LogEntry, 0, 256)}
	// 数据层必须在窗口加载页面之前就绪：Wails 的 OnStartup 与前端首个请求存在竞争，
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
	debugWrite("BIND startup, exe dir=" + mifit.AppDir())

	a.ensureStore()
	a.log("info", "程序已启动，工作目录：%s", mifit.AppDir())

	// 已有同步导入库则直接用；否则回落到离线看板库
	if a.store != nil && !a.store.Empty() {
		a.log("ok", "看板数据源：%s", a.store.Path())
	} else {
		a.log("warn", "尚未导入任何本地数据，看板将显示空态；可在左下角登录并同步")
	}

	// 清掉历史遗留的 1970 脏数据（时间戳单位错误那批），再用本地 synced_data 补回正确值。
	// 清理本身很快（只动 exe 同级那份几百 KB ~ 几 MB 的小库），补数据放到后台。
	a.repairLegacyDates()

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
	a.mu.Unlock()
	a.log("ok", "已加载本地登录态（账号 %s，保存于 %s），无需重新扫码", cfg.UserID, cfg.SavedAt)

	// 先把本地缓存的昵称/头像顶上，界面秒出；再去云端刷一遍（失败就保持缓存）
	a.applyCachedProfile(cfg)
	go a.refreshProfile(sess)

	if ms, err := readManifest(); err == nil {
		a.lastSync = ms.SyncedAt
		a.log("info", "上次同步时间：%s", ms.SyncedAt)
	}
}

// repairLegacyDates 启动时清掉 date < 2015-01-01 的异常记录，并在后台把
// synced_data/*.json 重新导入一次，让这些天的数据用正确的时间戳补回来。
func (a *App) repairLegacyDates() {
	dbPath := filepath.Join(mifit.AppDir(), "health.db")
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
func (a *App) openStore() {
	path := dash.ResolveDBPath(mifit.AppDir())
	st, err := dash.Open(path)
	if err != nil {
		a.log("warn", "打开看板数据库失败（按空态处理）：%v", err)
		st, _ = dash.Open("")
	}
	a.mu.Lock()
	a.store = st
	a.mu.Unlock()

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
			if days <= 0 {
				days = 365
			}
			res, err := a.SyncHealthData(days)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "counts": res.Counts}, nil
		},
	}}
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
	a.mu.Unlock()

	out := AppStatus{
		ExeDir:     mifit.AppDir(),
		DataDir:    mifit.DataDir(),
		ConfigPath: mifit.ConfigPath(),
		Syncing:    syncing,
		LastSync:   last,
		Version:    appVersion,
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

	a.log("info", "正在向小米账号服务申请登录二维码…")
	qr, err := mifit.StartQRLogin("cn")
	if err != nil {
		a.log("error", "获取二维码失败：%v", err)
		return QRInfo{}, err
	}
	a.mu.Lock()
	a.qr = qr
	a.mu.Unlock()
	a.log("ok", "二维码已生成，请用「小米运动健康」或「小米账号」App 扫码")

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
	already := a.sess != nil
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
		if err := a.finishLogin(qr); err != nil {
			out.Status = "failed"
			out.Message = err.Error()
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
	a.mu.Unlock()
	if sess == nil {
		return LoginState{Status: "none", Message: "未登录"}
	}
	return LoginState{
		Status:   "logged_in",
		Message:  "已登录",
		UserID:   sess.UserID,
		LoggedIn: true,
	}
}

// finishLogin 用扫码得到的 passToken 换取 serviceToken 并保存配置。
func (a *App) finishLogin(qr *mifit.QRLoginSession) error {
	a.mu.Lock()
	if a.exchanging {
		a.mu.Unlock()
		return nil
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
		return fmt.Errorf("扫码结果缺少必要凭据")
	}
	a.log("info", "手机端已确认（账号 %s），正在换取云端登录态…", uid)

	sess, err := mifit.ExchangeCredentials(uid, cuserID, token, "cn")
	if err != nil {
		a.log("error", "换取登录态失败：%v", err)
		return err
	}
	if err := mifit.SaveConfig(sess, ""); err != nil {
		a.log("warn", "登录态保存失败：%v", err)
	} else {
		a.log("ok", "登录态已保存到 %s", mifit.ConfigPath())
	}

	a.mu.Lock()
	a.sess = sess
	a.cfg = &mifit.StoredConfig{Version: 1, UserID: sess.UserID, Region: sess.Region, SavedAt: time.Now().Format(time.RFC3339)}
	a.mu.Unlock()

	qr.Stop()
	a.mu.Lock()
	a.qr = nil
	a.mu.Unlock()

	// 登录成功后立刻拉昵称与头像，界面不用等下一轮启动
	go a.refreshProfile(sess)

	a.log("info", "正在校验云端连通性…")
	probe, err := sess.FetchFitnessKey("steps", time.Now().AddDate(0, 0, -1).Unix(), time.Now().Unix(), nil)
	if err != nil {
		a.log("warn", "云端校验未通过：%v", err)
	} else {
		a.log("ok", "云端校验通过，最近一天步数记录 %d 条", len(probe))
	}
	return nil
}

// SyncHealthData 拉取最近 days 天的健康数据（阻塞版，供 /api/sync 与自检使用）。
func (a *App) SyncHealthData(days int) (mifit.SyncResult, error) {
	a.mu.Lock()
	if a.syncing {
		a.mu.Unlock()
		return mifit.SyncResult{}, fmt.Errorf("同步正在进行中")
	}
	sess := a.sess
	if sess == nil {
		a.mu.Unlock()
		a.log("error", "尚未登录，无法同步")
		return mifit.SyncResult{}, fmt.Errorf("尚未登录，请先扫码登录")
	}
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
	a.mu.Lock()
	if a.syncing {
		st := a.state
		a.mu.Unlock()
		return st, nil
	}
	sess := a.sess
	if sess == nil {
		a.mu.Unlock()
		return SyncState{}, fmt.Errorf("尚未登录，请先扫码登录")
	}
	a.syncing = true
	a.state = SyncState{Running: true, Percent: 1, Stage: "正在启动同步…", Days: days,
		StartedAt: time.Now().Format(time.RFC3339), LastSync: a.lastSync}
	st := a.state
	a.mu.Unlock()

	go func() {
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
	if days <= 0 {
		days = 365
	}

	a.log("info", "开始同步最近 %d 天数据…", days)
	res := mifit.RunSync(sess, days, a.log, a.progress)

	a.mu.Lock()
	a.lastSync = res.FinishedAt
	a.mu.Unlock()

	if err := mifit.SaveConfig(sess, ""); err != nil {
		a.log("warn", "同步后更新登录态失败：%v", err)
	}

	// 把刚落盘的 JSON 汇总进看板库，界面会立刻刷出真实数据
	a.progress(92, "正在写入看板数据库…")
	dbPath := filepath.Join(mifit.AppDir(), "health.db")
	imp, err := dash.ImportSynced(mifit.DataDir(), dbPath)
	if err != nil {
		a.log("warn", "导入看板数据库失败：%v", err)
	} else {
		a.log("ok", "已导入看板库：日汇总 %d / 采样 %d / 睡眠 %d / 运动 %d",
			imp.Daily, imp.Vital, imp.Sleep, imp.Workouts)
		a.mu.Lock()
		a.imported = imp
		st := a.store
		a.mu.Unlock()
		if st != nil {
			if err := st.Reload(dbPath); err != nil {
				a.log("warn", "重新加载看板库失败：%v", err)
			}
		}
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "app:data-updated", map[string]any{
				"daily": imp.Daily, "vital": imp.Vital, "sleep": imp.Sleep, "workouts": imp.Workouts,
			})
		}
	}

	a.mu.Lock()
	a.state.Percent = 100
	a.state.Stage = "同步完成"
	a.state.OK = len(res.Errors) == 0
	a.state.Running = false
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
