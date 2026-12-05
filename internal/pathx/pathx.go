// Package pathx 统一应用的落盘位置。
//
// 旧版本把 health.db / synced_data / sync_config.json 全部写在 exe 同级目录，
// 而 exe 又放在桌面上 —— 结果桌面上铺了 300 多 MB 的数据库和一个 synced_data。
// 现在统一收进 Windows 标准缓存目录：
//
//	%LocalAppData%\MiHealthOffline\
//	  config\   sync_config.json / user_avatar.jpg / app_settings.json
//	  data\     health.db / synced_data\
//	  webview2_cache\   Edge WebView2 的用户数据
//
// os.UserCacheDir() 在 Windows 上就是 %LocalAppData%，不需要自己拼环境变量。
package pathx

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const appDirName = "MiHealthOffline"

// Root 应用唯一根目录。
func Root() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if base == "" {
		// 极端兜底：UserCacheDir 与 LOCALAPPDATA 都拿不到时退回临时目录，
		// 宁可位置不标准也不能让启动直接失败。
		base = os.TempDir()
	}
	return filepath.Join(base, appDirName)
}

func ConfigDir() string  { return filepath.Join(Root(), "config") }
func DataDir() string    { return filepath.Join(Root(), "data") }
func SyncDir() string    { return filepath.Join(DataDir(), "synced_data") }
func WebviewDir() string { return filepath.Join(Root(), "webview2_cache") }

func ConfigFile() string   { return filepath.Join(ConfigDir(), "sync_config.json") }
func AvatarFile() string   { return filepath.Join(ConfigDir(), "user_avatar.jpg") }
func SettingsFile() string { return filepath.Join(ConfigDir(), "app_settings.json") }
func DesktopLog() string   { return filepath.Join(ConfigDir(), "migration.log") }

// DefaultDB 没有被用户改过目录时使用的库路径。
func DefaultDB() string { return filepath.Join(DataDir(), "health.db") }

// ExeDir 返回 exe 所在目录（只用于「从旧位置找回数据」和自检标记，不再往里写业务数据）。
// PrimaryDesktop 返回当前用户桌面路径，优先注册表里的真实位置
// （用户目录搬家后 %USERPROFILE%\Desktop 可能只是个空壳）。
func PrimaryDesktop() string {
	if ds := desktopDirs(); len(ds) > 0 {
		return ds[0]
	}
	return ""
}

func ExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		if wd, err2 := os.Getwd(); err2 == nil {
			return wd
		}
		return "."
	}
	return filepath.Dir(exe)
}

// Ensure 建好三个子目录。
func Ensure() error {
	for _, d := range []string{ConfigDir(), DataDir(), WebviewDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("创建目录 %s 失败: %w", d, err)
		}
	}
	return nil
}

// Settings 用户自定义设置，持久化在 config\app_settings.json。
// 升级换 exe 时只要这份文件还在，库路径就跟着走，不需要重新指一次。
type Settings struct {
	// DBPath 当前 health.db 的绝对路径（改过目录后是用户选的那个）。
	DBPath string `json:"db_path,omitempty"`
	// DBDir 用户选定的存放目录（DBPath 的 dir 部分，冗余存一份便于界面展示）。
	DBDir string `json:"db_dir,omitempty"`
	// SyncDir 原始同步缓存的目录，默认 data\synced_data。
	SyncDir string `json:"sync_dir,omitempty"`
	// KeepDesktopClean 迁移完成后清理桌面残留（默认 true）。
	KeepDesktopClean bool `json:"keep_desktop_clean"`
	// Migrated 迁移脚本是否已经跑过（跑过一次就不再重复扫描候选目录）。
	Migrated bool   `json:"migrated"`
	Updated  string `json:"updated_at,omitempty"`
}

func defaultSettings() *Settings {
	return &Settings{KeepDesktopClean: true}
}

// LoadSettings 读设置；文件不存在或损坏都返回默认值，绝不让界面因为设置坏掉而起不来。
func LoadSettings() *Settings {
	buf, err := os.ReadFile(SettingsFile())
	if err != nil {
		return defaultSettings()
	}
	var s Settings
	if err := json.Unmarshal(buf, &s); err != nil {
		return defaultSettings()
	}
	return &s
}

// SaveSettings 原子写。
func SaveSettings(s *Settings) error {
	if s == nil {
		return nil
	}
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		return err
	}
	s.Updated = time.Now().Format(time.RFC3339)
	buf, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path := SettingsFile()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SyncDirOf 返回实际使用的同步缓存目录。
func SyncDirOf(s *Settings) string {
	if s != nil && strings.TrimSpace(s.SyncDir) != "" {
		return s.SyncDir
	}
	return SyncDir()
}

// ActiveDB 当前要打开的库：设置里的路径优先，没有就用 data\health.db。
func ActiveDB() string {
	s := LoadSettings()
	if strings.TrimSpace(s.DBPath) != "" {
		return s.DBPath
	}
	return DefaultDB()
}
