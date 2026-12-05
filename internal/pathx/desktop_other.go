//go:build !windows

package pathx

import (
	"os"
	"path/filepath"
)

func desktopDirs() []string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return nil
	}
	return []string{filepath.Join(home, "Desktop")}
}
