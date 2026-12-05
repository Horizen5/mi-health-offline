//go:build windows

package pathx

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// desktopDirs 返回真正的桌面目录。
//
// 不能直接用 %USERPROFILE%\Desktop：这台机器的用户目录迁到了 D 盘，
// C:\Users\Administrator\Desktop 只是迁移遗留的空壳，真正的桌面在
// D:\Users\Administrator\Desktop。资源管理器的实际位置记在注册表
// User Shell Folders 里，读它最准。
func desktopDirs() []string {
	out := []string{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = os.ExpandEnv(p)
		abs, err := filepath.Abs(p)
		if err == nil {
			p = abs
		}
		for _, x := range out {
			if strings.EqualFold(x, p) {
				return
			}
		}
		out = append(out, p)
	}

	for _, key := range []string{
		`Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\Shell Folders`,
	} {
		k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if v, _, err := k.GetStringValue("Desktop"); err == nil {
			add(v)
		}
		k.Close()
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		add(filepath.Join(home, "Desktop"))
		add(filepath.Join(home, "OneDrive", "Desktop"))
	}
	return out
}
