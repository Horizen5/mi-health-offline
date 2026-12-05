package main

import (
	"io/fs"
	"testing"
)

// 确认内嵌资源在 FS 中的真实路径，决定 AssetServer 是否需要 Sub。
func TestEmbeddedAssets(t *testing.T) {
	if _, err := fs.ReadFile(assets, "frontend/dist/index.html"); err != nil {
		t.Fatalf("frontend/dist/index.html 不可读: %v", err)
	}
	if _, err := fs.ReadFile(assets, "index.html"); err != nil {
		t.Logf("index.html 根路径不可读（预期）: %v", err)
	} else {
		t.Logf("index.html 根路径可读")
	}
	_ = fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Logf("asset: %s", path)
		}
		return nil
	})
}
