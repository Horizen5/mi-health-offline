package main

// 设置中心的后端能力：库路径查看/迁移、冷备份、外部库合并、区间导出。
//
// 全部通过 Wails 原生对话框选路径（runtime.OpenDirectoryDialog 等），
// 不自己在界面里造文件浏览器——原生对话框可靠、能处理网络盘与权限。

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"
	"syncapp/internal/pathx"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// SettingsInfo 设置中心首屏需要的一切。
type SettingsInfo struct {
	DBPath     string `json:"db_path"`
	DBDir      string `json:"db_dir"`
	DBSize     int64  `json:"db_size"`
	DataDir    string `json:"data_dir"`
	SyncDir    string `json:"sync_dir"`
	ConfigDir  string `json:"config_dir"`
	RootDir    string `json:"root_dir"`
	Rows       int64  `json:"rows"`
	Dates      int    `json:"dates"`
	Version    string `json:"version"`
	MigratedAt string `json:"migrated_at"`
	Desktop    string `json:"desktop"`
	Moved      bool   `json:"moved,omitempty"`
}

func (a *App) settingsInfo() SettingsInfo {
	st := LoadSettingsSnapshot()
	db := mifit.DBPath()
	size := int64(0)
	if s, err := os.Stat(db); err == nil {
		size = s.Size()
	}
	rows, dates := int64(0), 0
	if a.store != nil {
		// RowCount 只读缓存；状态栏还没请求过 /api/health 时它是 0，
		// 这里补一次统计，免得设置中心把记录数显示成 0。
		rows = a.store.RowCount()
		if rows == 0 {
			_, rows = a.store.EnsureCounts()
		}
		dates = len(a.store.Dates())
	}
	return SettingsInfo{
		DBPath: db, DBDir: filepath.Dir(db), DBSize: size,
		DataDir: pathx.DataDir(), SyncDir: mifit.DataDir(), ConfigDir: pathx.ConfigDir(),
		RootDir: pathx.Root(), Rows: rows, Dates: dates,
		Version: appVersion, MigratedAt: st.Updated,
		Desktop: pathx.PrimaryDesktop(),
	}
}

// LoadSettingsSnapshot 给 main 包用的薄包装（pathx.LoadSettings 的别名）。
func LoadSettingsSnapshot() *pathx.Settings { return pathx.LoadSettings() }

// GetSettings 供设置弹窗读取。
func (a *App) GetSettings() SettingsInfo { return a.settingsInfo() }

// ChangeDBDir 选一个目录，把 health.db 搬过去并重新打开。
func (a *App) ChangeDBDir() (SettingsInfo, error) {
	if a.ctx == nil {
		return a.settingsInfo(), fmt.Errorf("窗口尚未就绪")
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:                "选择数据库存放目录",
		DefaultDirectory:     filepath.Dir(mifit.DBPath()),
		CanCreateDirectories: true,
	})
	if err != nil {
		return a.settingsInfo(), err
	}
	if strings.TrimSpace(dir) == "" {
		return a.settingsInfo(), nil // 用户取消
	}
	old := mifit.DBPath()
	if strings.EqualFold(filepath.Clean(dir), filepath.Clean(filepath.Dir(old))) {
		return a.settingsInfo(), nil
	}

	a.log("info", "正在把数据库迁到 %s…", dir)
	// 先放掉只读连接，否则 Windows 上复制没问题、覆盖改名会失败
	a.closeStore()
	newPath, err := dash.MoveToDir(old, dir)
	if err != nil {
		a.openStore()
		a.log("error", "迁移数据库失败：%v（仍在使用原位置）", err)
		return a.settingsInfo(), err
	}
	s := pathx.LoadSettings()
	s.DBPath, s.DBDir = newPath, dir
	if err := pathx.SaveSettings(s); err != nil {
		a.log("warn", "保存库路径设置失败：%v", err)
	}
	a.openStoreAt(newPath)
	a.log("ok", "数据库已迁到 %s", newPath)

	// 旧文件确认新库能读之后再删，删不掉也不影响使用
	if !strings.EqualFold(filepath.Clean(old), filepath.Clean(newPath)) {
		if st, e := os.Stat(old); e == nil && st.Size() > 0 {
			if err := os.Remove(old); err == nil {
				_ = os.Remove(old + "-wal")
				_ = os.Remove(old + "-shm")
				a.log("ok", "已删除原位置的旧库（%.1f MB）", float64(st.Size())/1024/1024)
			} else {
				a.log("warn", "原位置旧库删除失败（不影响使用）：%v", err)
			}
		}
	}
	a.emitDataUpdated("db-moved")
	info := a.settingsInfo()
	info.Moved = true
	return info, nil
}

// ExportBackup 冷备份到用户选的位置。
func (a *App) ExportBackup() (map[string]any, error) {
	if a.ctx == nil {
		return nil, fmt.Errorf("窗口尚未就绪")
	}
	name := "health_backup_" + time.Now().Format("20060102") + ".db"
	def := filepath.Join(defaultSaveDir(), name)
	out, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:                "导出数据库备份",
		DefaultFilename:      name,
		DefaultDirectory:     defaultSaveDir(),
		Filters:              []runtime.FileFilter{{DisplayName: "SQLite 数据库", Pattern: "*.db"}},
		CanCreateDirectories: true,
	})
	_ = def
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, err
	}
	n, err := dash.BackupDB(mifit.DBPath(), out)
	if err != nil {
		a.log("error", "备份失败：%v", err)
		return nil, err
	}
	a.log("ok", "数据库已备份到 %s（%.1f MB）", out, float64(n)/1024/1024)
	return map[string]any{"ok": true, "path": out, "bytes": n}, nil
}

// ImportDatabase 选一个外部 .db 无损并进来。
func (a *App) ImportDatabase() (map[string]any, error) {
	if a.ctx == nil {
		return nil, fmt.Errorf("窗口尚未就绪")
	}
	src, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            "选择要合并的数据库",
		DefaultDirectory: defaultSaveDir(),
		Filters:          []runtime.FileFilter{{DisplayName: "SQLite 数据库", Pattern: "*.db"}},
	})
	if err != nil || strings.TrimSpace(src) == "" {
		return nil, err
	}
	a.log("info", "正在合并 %s…", src)
	ins, days, err := dash.MergeExternal(src, mifit.DBPath())
	if err != nil {
		a.log("error", "合并失败：%v", err)
		return nil, err
	}
	total := int64(0)
	for _, v := range ins {
		total += v
	}
	a.log("ok", "合并完成：新增 %d 条（日汇总 %d / 采样 %d / 睡眠 %d / 运动 %d），现共 %d 天",
		total, ins["daily_summary"], ins["vital_samples"], ins["sleep_stages"], ins["workout_records"], days)
	a.reloadStore()
	a.emitDataUpdated("db-import")
	return map[string]any{
		"ok": true, "source": src, "inserted": ins, "total": total, "days": days,
	}, nil
}

// ExportRangeData 导出区间数据；format = csv / md / json。
func (a *App) ExportRangeData(from, to, format string) (map[string]any, error) {
	if a.ctx == nil {
		return nil, fmt.Errorf("窗口尚未就绪")
	}
	switch format {
	case "csv", "md", "json":
	default:
		return nil, fmt.Errorf("不支持的格式 %s", format)
	}
	ext := map[string]string{"csv": "zip", "md": "md", "json": "json"}[format]
	name := fmt.Sprintf("小米健康数据_%s_%s.%s", strings.ReplaceAll(from, "-", ""), strings.ReplaceAll(to, "-", ""), ext)
	out, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title:                "导出数据",
		DefaultFilename:      name,
		DefaultDirectory:     defaultSaveDir(),
		CanCreateDirectories: true,
	})
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, err
	}
	res, err := dash.ExportData(mifit.DBPath(), from, to, format, out)
	if err != nil {
		a.log("error", "导出失败：%v", err)
		return nil, err
	}
	a.log("ok", "已导出 %s（%s ~ %s，%d 天，%.1f MB）",
		filepath.Base(res.Path), res.From, res.To, res.Days, float64(res.Bytes)/1024/1024)
	return map[string]any{
		"ok": true, "path": res.Path, "format": res.Format, "from": res.From, "to": res.To,
		"days": res.Days, "vital": res.Vital, "sleep": res.Sleep,
		"workouts": res.Workouts, "bytes": res.Bytes, "note": res.Note,
	}, nil
}

// OpenDBDir 在资源管理器里打开当前库所在目录。
func (a *App) OpenDBDir() error {
	dir := filepath.Dir(mifit.DBPath())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return exec.Command("explorer", dir).Start()
}

// ImportHistory 手动触发一次历史底座合并（设置里给个兜底按钮）。
func (a *App) ImportHistory() (map[string]any, error) {
	res, err := dash.EnsureHistory(pathx.ExeDir(), mifit.DBPath())
	if err != nil {
		return nil, err
	}
	a.reloadStore()
	a.emitDataUpdated("history")
	return map[string]any{"action": res.Action, "days": res.Days, "inserted": res.Inserted, "source": res.Source}, nil
}

func defaultSaveDir() string {
	dirs := pathx.LegacyDirs()
	for _, d := range dirs[:minInt(1, len(dirs))] {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	return pathx.DataDir()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func yesNo(b bool) string {
	if b {
		return "已找回"
	}
	return "无"
}
