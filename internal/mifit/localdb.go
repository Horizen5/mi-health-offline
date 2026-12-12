package mifit

// 断网时的账号资料兜底：在历史导出库目录里翻「用户资料」表。
//
// 线上接口拿了不东西又不该让界面空着，所以这里自己找：
// 目录下所有长得像 SQLite 的文件，表名含 user/account/profile/member，
// 再按列名（nick / alias / icon / avatar …）猜值。只读打开，绝不做写入。

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syncapp/internal/pathx"

	_ "modernc.org/sqlite"
)

// LocalProfileDirs 返回要扫描的目录（按优先级）。
func LocalProfileDirs() []string {
	out := []string{}
	if v := strings.TrimSpace(os.Getenv("MI_HEALTH_RAW_DIR")); v != "" {
		out = append(out, v)
		if !strings.HasSuffix(strings.ToLower(v), "db_extracted") {
			out = append(out, filepath.Join(v, "db_extracted"))
		}
	}
	out = append(out,
		filepath.Join("D:", string(filepath.Separator), "mi_health_offline", "raw", "db_extracted"),
		filepath.Join(AppDir(), "raw", "db_extracted"),
		filepath.Join(pathx.DataDir(), "raw", "db_extracted"),
		filepath.Join(pathx.Root(), "raw", "db_extracted"),
	)
	return out
}

var (
	tableKeys = []string{"user", "account", "profile", "member", "udata", "passport"}
	nickCols  = []string{"nick", "nickname", "miliao", "alias", "display", "user_name", "username"}
	iconCols  = []string{"icon", "avatar", "portrait", "headimg", "head_img", "photo"}
)

// ScanLocalProfile 在历史库里找昵称与头像地址；找不到返回空串。
func ScanLocalProfile() (nick, iconURL, where string) {
	for _, root := range LocalProfileDirs() {
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			continue
		}
		var found bool
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil {
				return nil
			}
			if info.IsDir() {
				if strings.Count(strings.TrimPrefix(p, root), string(filepath.Separator)) > 3 {
					return filepath.SkipDir
				}
				return nil
			}
			if info.Size() < 4096 || info.Size() > 256<<20 {
				return nil
			}
			if !looksLikeSQLite(p) {
				return nil
			}
			n, i, tb := scanOneDB(p)
			if n != "" || i != "" {
				nick, iconURL, where = n, i, p+" "+tb
				found = true
				return filepath.SkipAll
			}
			return nil
		})
		if found {
			return nick, iconURL, where
		}
	}
	return "", "", ""
}

func looksLikeSQLite(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	n, _ := io.ReadFull(f, head)
	return n == 16 && string(head) == "SQLite format 3\x00"
}

func scanOneDB(path string) (nick, iconURL, table string) {
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro&immutable=1"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", "", ""
	}
	defer db.Close()

	names, err := tableNames(db)
	if err != nil {
		return "", "", ""
	}
	for _, t := range names {
		low := strings.ToLower(t)
		match := false
		for _, k := range tableKeys {
			if strings.Contains(low, k) {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		n, i := probeTable(db, t)
		if n != "" || i != "" {
			return n, i, t
		}
	}
	return "", "", ""
}

func tableNames(db *sql.DB) ([]string, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil && s != "" {
			out = append(out, s)
		}
	}
	return out, rows.Err()
}

// probeTable 按列名猜出昵称/头像列，取前 20 行里第一条像样的值。
func probeTable(db *sql.DB, table string) (string, string) {
	cols, err := columnNames(db, table)
	if err != nil || len(cols) == 0 {
		return "", ""
	}
	var nickField, iconField string
	for _, c := range cols {
		lc := strings.ToLower(c)
		if nickField == "" && containsAny(lc, nickCols) {
			nickField = c
		}
		if iconField == "" && containsAny(lc, iconCols) {
			iconField = c
		}
	}
	if nickField == "" && iconField == "" {
		return "", ""
	}

	sel := "*"
	if nickField != "" && iconField != "" && nickField != iconField {
		sel = quoteIdent(nickField) + "," + quoteIdent(iconField)
	} else if nickField != "" {
		sel = quoteIdent(nickField)
	} else {
		sel = quoteIdent(iconField)
	}
	rows, err := db.Query(fmt.Sprintf(`SELECT %s FROM %s LIMIT 20`, sel, quoteIdent(table)))
	if err != nil {
		return "", ""
	}
	defer rows.Close()

	for rows.Next() {
		var n, i any
		switch {
		case nickField != "" && iconField != "" && nickField != iconField:
			if rows.Scan(&n, &i) != nil {
				continue
			}
		case nickField != "" && iconField == "":
			if rows.Scan(&n) != nil {
				continue
			}
		case iconField != "" && nickField == "":
			if rows.Scan(&i) != nil {
				continue
			}
		default:
			if rows.Scan(&n) != nil {
				continue
			}
			i = n
		}
		ns, is := textOf(n), textOf(i)
		nick, iconURL := pickNick(ns, is)
		if nick != "" || iconURL != "" {
			return nick, iconURL
		}
	}
	return "", ""
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func columnNames(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, quoteIdent(table)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

func textOf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case []byte:
		return strings.TrimSpace(string(x))
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", x))
	}
}

// pickNick 把「一个像名字的值」和「一个像图片地址的值」分开。
func pickNick(a, b string) (string, string) {
	pick := func(s string) (nick, icon string) {
		if s == "" {
			return "", ""
		}
		ls := strings.ToLower(s)
		if strings.HasPrefix(ls, "http://") || strings.HasPrefix(ls, "https://") {
			return "", s
		}
		if len([]rune(s)) > 32 {
			return "", ""
		}
		return s, ""
	}
	n1, i1 := pick(a)
	n2, i2 := pick(b)
	nick := n1
	if nick == "" {
		nick = n2
	}
	icon := i1
	if icon == "" {
		icon = i2
	}
	return nick, icon
}

func containsAny(s string, keys []string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}
