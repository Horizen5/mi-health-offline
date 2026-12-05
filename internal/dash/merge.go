package dash

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// historyMinDate / historyMinDays 用来判断主库是不是「只有最近一段」。
// 正常同步出来的库最多 365 天；超过 600 天说明历史底座已经进来了。
const (
	historyMinDate = "2025-01-01"
	historyMinDays = 600
)

// MergeResult 历史底座合并结果。
type MergeResult struct {
	Action   string           `json:"action"` // copied / merged / skipped / none
	Source   string           `json:"source"`
	Target   string           `json:"target"`
	Inserted map[string]int64 `json:"inserted"`
	Days     int64            `json:"days"`
}

// HistoryCandidates 历史底座库的候选位置（按顺序找第一个存在的）。
func HistoryCandidates(exeDir string) []string {
	out := []string{}
	if p := os.Getenv("MI_HEALTH_HISTORY_DB"); p != "" {
		out = append(out, p)
	}
	out = append(out,
		`<自定义库路径>`,
		filepath.Join(exeDir, "clean_health.db"),
		filepath.Join(exeDir, "synced_data", "clean_health.db"),
	)
	return out
}

func pickHistory(exeDir, target string) string {
	for _, p := range HistoryCandidates(exeDir) {
		if p == "" {
			continue
		}
		if samePath(p, target) {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p
		}
	}
	return ""
}

func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(a, b)
	}
	return strings.EqualFold(aa, bb)
}

func countHistoryDays(db *sql.DB) int64 {
	var n int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM daily_summary WHERE date < ?`, historyMinDate).Scan(&n)
	return n
}

func countAllDays(db *sql.DB) int64 {
	var n int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM daily_summary WHERE date >= ?`, minValidDate).Scan(&n)
	return n
}

// EnsureHistory 让主库带上历史底座，避免空的 health.db 把 6 年历史挡在外面。
//
//   - 主库不存在：直接整库复制过去，之后所有同步都写进这一份
//   - 主库存在但缺历史（2025 年前一天都没有）：ATTACH 后 INSERT OR IGNORE，
//     只补主库没有的行，主库里较新的同步结果不会被覆盖
//
// 重复调用是安全的：判定为「历史已在」就直接返回。
func EnsureHistory(exeDir, target string) (MergeResult, error) {
	res := MergeResult{Target: target, Inserted: map[string]int64{}}
	src := pickHistory(exeDir, target)
	res.Source = src

	if target == "" {
		res.Action = "none"
		return res, nil
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		if src == "" {
			res.Action = "none"
			return res, nil
		}
		if err := copyFile(src, target); err != nil {
			return res, fmt.Errorf("复制历史库失败: %w", err)
		}
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(target))
		if err != nil {
			return res, err
		}
		defer db.Close()
		res.Days = countAllDays(db)
		res.Action = "copied"
		return res, nil
	}
	if src == "" {
		res.Action = "none"
		return res, nil
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(target)+"?_pragma=busy_timeout(8000)")
	if err != nil {
		return res, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schemaSQL); err != nil {
		return res, err
	}
	have := countHistoryDays(db)
	res.Days = countAllDays(db)
	if have >= historyMinDays {
		res.Action = "skipped"
		return res, nil
	}

	// ATTACH 外部库，按主键 INSERT OR IGNORE 只补空缺
	if _, err := db.Exec(`ATTACH DATABASE ? AS hist`, src); err != nil {
		return res, fmt.Errorf("挂载历史库失败: %w", err)
	}
	defer func() { _, _ = db.Exec(`DETACH DATABASE hist`) }()

	tx, err := db.Begin()
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []struct {
		table string
		sql   string
	}{
		{"daily_summary", `INSERT OR IGNORE INTO main.daily_summary
			(date, day_start_ms, steps, distance_m, floors, calories, active_calories,
			 rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
			 sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids, updated_at_ms)
			SELECT date, day_start_ms, steps, distance_m, floors, calories, active_calories,
			 rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
			 sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids, updated_at_ms
			FROM hist.daily_summary WHERE date >= ?`},
		{"vital_samples", `INSERT OR IGNORE INTO main.vital_samples
			(date, ts_ms, metric_type, value, source_key, sid)
			SELECT date, ts_ms, metric_type, value, source_key, sid
			FROM hist.vital_samples WHERE date >= ? AND ts_ms >= 100000000000`},
		{"sleep_stages", `INSERT OR IGNORE INTO main.sleep_stages
			(date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid)
			SELECT date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid
			FROM hist.sleep_stages WHERE date >= ? AND session_start_ms >= 100000000000`},
		{"workout_records", `INSERT OR IGNORE INTO main.workout_records
			(date, sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
			 avg_hr, max_hr, min_hr, steps, sport_type, avg_pace, avg_speed, train_effect, raw_json, sid)
			SELECT date, sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
			 avg_hr, max_hr, min_hr, steps, sport_type, avg_pace, avg_speed, train_effect, raw_json, sid
			FROM hist.workout_records WHERE date >= ? AND start_ms >= 100000000000`},
	}
	for _, s := range stmts {
		r, err := tx.Exec(s.sql, minValidDate)
		if err != nil {
			// 历史库可能缺列（更老的 schema），缺表/缺列就跳过这张，不影响其它表
			if strings.Contains(err.Error(), "no such") {
				continue
			}
			return res, fmt.Errorf("合并 %s 失败: %w", s.table, err)
		}
		n, _ := r.RowsAffected()
		res.Inserted[s.table] = n
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	res.Days = countAllDays(db)
	res.Action = "merged"
	return res, nil
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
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
	return os.Rename(tmp, dst)
}
