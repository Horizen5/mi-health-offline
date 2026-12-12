package pathx

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Migrated 迁移结果，启动日志逐项打印。
type Migrated struct {
	ConfigFrom string   `json:"config_from,omitempty"`
	AvatarFrom string   `json:"avatar_from,omitempty"`
	DBFrom     string   `json:"db_from,omitempty"`
	DBBytes    int64    `json:"db_bytes,omitempty"`
	SyncFrom   string   `json:"sync_from,omitempty"`
	Removed    []string `json:"removed,omitempty"`
	Skipped    []string `json:"skipped,omitempty"`
	Errors     []string `json:"errors,omitempty"`
}

// LegacyDirs 需要扫描的旧位置，按优先级排序。
// 桌面排最前：上一个版本把库和登录态都写在 exe 同级，而 exe 就在桌面上。
func LegacyDirs() []string {
	out := []string{}
	add := func(d string) {
		if d == "" {
			return
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			abs = d
		}
		for _, x := range out {
			if strings.EqualFold(x, abs) {
				return
			}
		}
		out = append(out, abs)
	}
	for _, d := range desktopDirs() {
		add(d)
		// 桌面上的子目录也要扫一层：上一版为了“对照”把 exe、库、登录态
		// 一起放进了一个文件夹，只扫桌面根层就会漏掉整份登录状态。
		if ents, err := os.ReadDir(d); err == nil {
			for _, e := range ents {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				sub := filepath.Join(d, e.Name())
				if _, err := os.Stat(filepath.Join(sub, "sync_config.json")); err == nil {
					add(sub)
					continue
				}
				if st, err := os.Stat(filepath.Join(sub, "health.db")); err == nil && !st.IsDir() && st.Size() > 1<<20 {
					add(sub)
				}
			}
		}
	}
	add(`D:\mi_health_offline`)
	add(ExeDir())
	if appData := os.Getenv("APPDATA"); appData != "" {
		add(filepath.Join(appData, "MiHealthOffline"))
	}
	// 根目录本身也扫一遍：老版本可能已经把东西搬进来过
	add(Root())
	return out
}

type cfgPick struct {
	path string
	mod  time.Time
}

func validConfigFile(p string) (cfgPick, bool) {
	buf, err := os.ReadFile(p)
	if err != nil || len(buf) == 0 {
		return cfgPick{}, false
	}
	var c struct {
		UserID  string `json:"user_id"`
		Payload string `json:"payload"`
		SavedAt string `json:"saved_at"`
	}
	if err := json.Unmarshal(buf, &c); err != nil {
		return cfgPick{}, false
	}
	if strings.TrimSpace(c.UserID) == "" || strings.TrimSpace(c.Payload) == "" {
		return cfgPick{}, false
	}
	t := time.Time{}
	if c.SavedAt != "" {
		if x, e := time.Parse(time.RFC3339, c.SavedAt); e == nil {
			t = x
		}
	}
	if t.IsZero() {
		if st, e := os.Stat(p); e == nil {
			t = st.ModTime()
		}
	}
	return cfgPick{path: p, mod: t}, true
}

// isSQLite 只看文件头，不打开数据库（迁移阶段还没建连接）。
func isSQLite(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return string(head) == "SQLite format 3\x00"
}

func dirSize(p string) int64 {
	var total int64
	_ = filepath.Walk(p, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// copyOne 复制单个文件并核对字节数；先写 .tmp 再改名，避免半个文件留在目标位。
func copyOne(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if n != st.Size() {
		os.Remove(tmp)
		return fmt.Errorf("字节数不符（%d != %d）", n, st.Size())
	}
	return os.Rename(tmp, dst)
}

// copyWithSidecar 连 -wal / -shm 一起复制：库可能是热备状态，
// 只拷主文件会丢掉还在 WAL 里的最新数据。
func copyWithSidecar(src, dst string) error {
	if err := copyOne(src, dst); err != nil {
		return err
	}
	for _, ext := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(src + ext); err == nil {
			_ = copyOne(src+ext, dst+ext)
		}
	}
	return nil
}

func copyDirTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if err := copyOne(p, target); err != nil {
			return err
		}
		return nil
	})
}

// Migrate 把旧版本的登录态、头像与主库收进 Root，然后清掉桌面残留。
//
// 只跑一次（Settings.Migrated）。任何一步失败都只记录到 Errors，不影响启动：
// 最坏情况是照旧需要重新登录、重新指一次库，而不是软件打不开。
func Migrate(logf func(level, format string, args ...any)) Migrated {
	res := Migrated{}
	if logf == nil {
		logf = func(string, string, ...any) {}
	}
	if err := Ensure(); err != nil {
		res.Errors = append(res.Errors, err.Error())
		return res
	}

	// 只跑一次：已迁移过则直接返回，避免每次启动重复扫桌面和覆盖检查
	cur := LoadSettings()
	if cur.Migrated {
		return res
	}
	dirs := LegacyDirs()

	// ------------------------------------------------ 登录态
	if _, err := os.Stat(ConfigFile()); err != nil {
		var best cfgPick
		for _, d := range dirs {
			p := filepath.Join(d, "sync_config.json")
			if pick, ok := validConfigFile(p); ok && pick.mod.After(best.mod) {
				best = pick
			}
		}
		if best.path != "" {
			if err := copyOne(best.path, ConfigFile()); err != nil {
				res.Errors = append(res.Errors, "复制登录态失败: "+err.Error())
			} else {
				res.ConfigFrom = best.path
				logf("ok", "已找回上一版登录态：%s", best.path)
			}
		}
	}

	// ------------------------------------------------ 头像
	if _, err := os.Stat(AvatarFile()); err != nil {
		// 优先用登录态所在目录的，其次任意候选目录
		tries := []string{}
		if res.ConfigFrom != "" {
			tries = append(tries, filepath.Dir(res.ConfigFrom))
		}
		tries = append(tries, dirs...)
		for _, d := range tries {
			p := filepath.Join(d, "user_avatar.jpg")
			if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
				if err := copyOne(p, AvatarFile()); err != nil {
					res.Errors = append(res.Errors, "复制头像失败: "+err.Error())
				} else {
					res.AvatarFrom = p
					logf("ok", "已找回账号头像：%d KB", st.Size()/1024)
				}
				break
			}
		}
	}

	// ------------------------------------------------ 主库
	active := DefaultDB()
	if strings.TrimSpace(cur.DBPath) != "" {
		active = cur.DBPath
	}
	type dbPick struct {
		path string
		size int64
	}
	var best dbPick
	for _, d := range dirs {
		for _, name := range []string{"health.db", "clean_health.db"} {
			p := filepath.Join(d, name)
			st, err := os.Stat(p)
			if err != nil || st.IsDir() || st.Size() < 1024 {
				continue
			}
			if !isSQLite(p) {
				continue
			}
			if st.Size() > best.size {
				best = dbPick{p, st.Size()}
			}
		}
	}

	haveTarget := false
	var targetSize int64
	if st, err := os.Stat(active); err == nil && !st.IsDir() {
		haveTarget = true
		targetSize = st.Size()
	}
	switch {
	case best.path == "":
		// 没有可搬的库：保持现状
	case !haveTarget:
		if err := copyWithSidecar(best.path, active); err != nil {
			res.Errors = append(res.Errors, "复制主库失败: "+err.Error())
		} else {
			res.DBFrom, res.DBBytes = best.path, best.size
			logf("ok", "已迁入主库：%s（%.1f MB）", best.path, float64(best.size)/1024/1024)
		}
	case best.size > targetSize*2 && best.size-targetSize > 64<<20:
		// 目标库明显更小（旧版只同步过几十天），用完整的那份覆盖，旧库留档
		bak := active + ".before-migrate-" + time.Now().Format("20060102-150405")
		if err := copyWithSidecar(active, bak); err != nil {
			res.Errors = append(res.Errors, "备份旧库失败: "+err.Error())
		}
		if err := copyWithSidecar(best.path, active); err != nil {
			res.Errors = append(res.Errors, "覆盖主库失败: "+err.Error())
		} else {
			res.DBFrom, res.DBBytes = best.path, best.size
			logf("ok", "主库比旧位置的小（%.0f MB → %.0f MB），已用完整那份覆盖，旧库备份 %s",
				float64(targetSize)/1024/1024, float64(best.size)/1024/1024, bak)
		}
	}

	// ------------------------------------------------ 同步缓存
	syncDir := SyncDirOf(cur)
	if _, err := os.Stat(syncDir); err != nil {
		for _, d := range dirs {
			p := filepath.Join(d, "synced_data")
			if st, err := os.Stat(p); err == nil && st.IsDir() && dirSize(p) > 0 {
				if err := copyDirTree(p, syncDir); err != nil {
					res.Errors = append(res.Errors, "复制同步缓存失败: "+err.Error())
				} else {
					res.SyncFrom = p
					logf("ok", "已迁入同步缓存：%s", p)
				}
				break
			}
		}
	}

	// ------------------------------------------------ 桌面清理
	if cur.KeepDesktopClean {
		res.Removed, res.Skipped = cleanDesktop(syncDir, logf)
	}

	cur.Migrated = true
	if err := SaveSettings(cur); err != nil {
		res.Errors = append(res.Errors, "保存设置失败: "+err.Error())
	}
	writeMigrateLog(res)
	return res
}

// cleanDesktop 删掉桌面上的残留。每条删除都必须先确认目标位置已有同样大小的副本，
// 确认不通过就跳过并记入 Skipped —— 宁可留个文件，也不能把唯一的库删了。
func cleanDesktop(syncDir string, logf func(string, string, ...any)) ([]string, []string) {
	removed := []string{}
	skipped := []string{}

	desks := desktopDirs()
	if len(desks) == 0 {
		return removed, skipped
	}
	// 桌面根层之外，桌面上那些装着 sync_config.json / health.db 的子文件夹
	// 也是同一份残留，一并按同样的规则判断后再清。
	roots := map[string]bool{}
	for _, d := range desks {
		roots[strings.ToLower(d)] = true
	}
	scan := append([]string{}, desks...)
	for _, d := range desks {
		ents, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(d, e.Name())
			if fileExists(filepath.Join(sub, "sync_config.json")) || fileExists(filepath.Join(sub, "health.db")) {
				scan = append(scan, sub)
			}
		}
	}
	desks = scan

	sameSize := func(a, b string) bool {
		sa, ea := os.Stat(a)
		sb, eb := os.Stat(b)
		if ea != nil || eb != nil {
			return false
		}
		return sa.Size() > 0 && sa.Size() == sb.Size()
	}

	del := func(p string) {
		if err := os.Remove(p); err != nil {
			skipped = append(skipped, p+"（"+err.Error()+"）")
			return
		}
		removed = append(removed, p)
	}

	active := DefaultDB()
	if s := LoadSettings(); strings.TrimSpace(s.DBPath) != "" {
		active = s.DBPath
	}

	for _, desk := range desks {
		if st, err := os.Stat(desk); err != nil || !st.IsDir() {
			continue
		}

		// 1) 登录态：新位置已有配置文件才删，并先在 config 里留一份档
		if p := filepath.Join(desk, "sync_config.json"); fileExists(p) {
			if fileExists(ConfigFile()) {
				_ = copyOne(p, filepath.Join(ConfigDir(), "sync_config.legacy.bak"))
				del(p)
			} else {
				skipped = append(skipped, p+"（新位置没有登录态）")
			}
		}

		// 2) 头像
		if p := filepath.Join(desk, "user_avatar.jpg"); fileExists(p) {
			if sameSize(p, AvatarFile()) {
				del(p)
			} else {
				skipped = append(skipped, p+"（新位置头像不一致）")
			}
		}

		// 3) 主库（含 -wal / -shm）：只有目标库字节数不小于它才删
		for _, name := range []string{"health.db", "clean_health.db"} {
			p := filepath.Join(desk, name)
			if !fileExists(p) {
				continue
			}
			if sameSize(p, active) {
				del(p)
				for _, ext := range []string{"-wal", "-shm"} {
					if fileExists(p + ext) {
						del(p + ext)
					}
				}
			} else {
				skipped = append(skipped, p+"（库大小与 "+active+" 不一致）")
			}
		}

		// 4) synced_data：目标目录里已经有内容才删
		if p := filepath.Join(desk, "synced_data"); dirExists(p) {
			if dirExists(syncDir) && dirSize(syncDir) > 0 {
				if err := os.RemoveAll(p); err != nil {
					skipped = append(skipped, p+"（"+err.Error()+"）")
				} else {
					removed = append(removed, p)
				}
			} else {
				skipped = append(skipped, p+"（新位置没有同步缓存）")
			}
		}

		// 5) *.WebView2 缓存目录：纯缓存，直接删
		if entries, err := os.ReadDir(desk); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasSuffix(strings.ToLower(name), ".webview2") {
					p := filepath.Join(desk, name)
					if err := os.RemoveAll(p); err != nil {
						skipped = append(skipped, p+"（"+err.Error()+"）")
					} else {
						removed = append(removed, p)
					}
				}
			}
		}
	}

	// 清空的桌面子文件夹顺手去掉，别留个空壳在那儿占着桌面
	for _, d := range desks {
		if roots[strings.ToLower(d)] {
			continue
		}
		if ents, err := os.ReadDir(d); err != nil || len(ents) > 0 {
			continue
		}
		if os.Remove(d) == nil {
			removed = append(removed, d)
		}
	}

	if len(removed) > 0 {
		logf("ok", "已清理桌面残留 %d 项", len(removed))
	}
	if len(skipped) > 0 {
		logf("info", "桌面有 %d 项按保护规则跳过（未确认落盘）", len(skipped))
	}
	return removed, skipped
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func writeMigrateLog(res Migrated) {
	// 什么都没做就不写。每次启动都留一个空段落，日志很快就成了噪声。
	if res.ConfigFrom == "" && res.AvatarFrom == "" && res.DBFrom == "" &&
		res.SyncFrom == "" && len(res.Removed) == 0 && len(res.Skipped) == 0 && len(res.Errors) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("== " + time.Now().Format("2006-01-02 15:04:05") + " ==\n")
	for _, line := range []struct{ k, v string }{
		{"config_from", res.ConfigFrom},
		{"avatar_from", res.AvatarFrom},
		{"db_from", res.DBFrom},
		{"sync_from", res.SyncFrom},
	} {
		if line.v != "" {
			b.WriteString(line.k + ": " + line.v + "\n")
		}
	}
	if len(res.Removed) > 0 {
		sort.Strings(res.Removed)
		b.WriteString("removed:\n  " + strings.Join(res.Removed, "\n  ") + "\n")
	}
	if len(res.Skipped) > 0 {
		b.WriteString("skipped:\n  " + strings.Join(res.Skipped, "\n  ") + "\n")
	}
	if len(res.Errors) > 0 {
		b.WriteString("errors:\n  " + strings.Join(res.Errors, "\n  ") + "\n")
	}
	b.WriteString("\n")
	f, err := os.OpenFile(DesktopLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(b.String())
}
