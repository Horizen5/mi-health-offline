package dash

// 日内时段切片：让「步数 / 活动热量」的「日」视图能画出 00:00 ~ 24:00 的分布。
//
// 数据来自小米云端返回的原始切片（synced_data/raw/steps.json、calories.json）。
// 同步落盘后由 ImportSynced 顺手写进 step_slices 表，历史窗口拉到 30 天时
// 切片也跟着攒下来，不需要每次重新请求云端。
//
// 聚合口径必须和官方日汇总一致：30 分钟桶内先按设备求和，再跨设备取最大值。
// 手机和手环记的是同一段路，两条 sid 直接相加会虚高 20%~90%
// （见 mifit/sync.go 的 bucketMax 注释）。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// sliceBucketMS 时段桶宽度。30 分钟与官方日汇总的合并口径一致，
// 一天正好 48 根柱子。
const sliceBucketMS = int64(30 * 60 * 1000)

const sliceSchema = `
CREATE TABLE IF NOT EXISTS step_slices (
  metric TEXT NOT NULL,        -- steps / distance / calories
  ts_ms INTEGER NOT NULL,      -- 切片起始时间（毫秒）
  date TEXT NOT NULL,
  sid TEXT NOT NULL,           -- 设备标识，用于跨设备去重
  value REAL NOT NULL,
  PRIMARY KEY (metric, ts_ms, sid)
);
CREATE INDEX IF NOT EXISTS idx_slice_date ON step_slices(date, metric);
`

type sliceRecord struct {
	Key   string `json:"key"`
	SID   string `json:"sid"`
	Time  int64  `json:"time"`
	Value string `json:"value"`
}

type sliceFile struct {
	Type    string        `json:"type"`
	Count   int           `json:"count"`
	Records []sliceRecord `json:"records"`
}

func readSliceFile(dataDir, name string) ([]sliceRecord, error) {
	buf, err := os.ReadFile(filepath.Join(dataDir, "raw", name))
	if err != nil {
		return nil, err
	}
	var f sliceFile
	if err := json.Unmarshal(buf, &f); err != nil {
		return nil, err
	}
	return f.Records, nil
}

// sliceValues 把 value 字段（JSON 字符串）里关心的几个数值取出来。
func sliceValues(raw string, keys ...string) map[string]float64 {
	out := map[string]float64{}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return out
	}
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			out[k] = v
		case string:
			var f float64
			if _, err := fmt.Sscanf(v, "%f", &f); err == nil {
				out[k] = f
			}
		}
	}
	return out
}

// IngestSlices 把 synced_data 里的原始切片写进主库，返回写入条数。
//
// 幂等：主键是 (metric, ts_ms, sid)，同一份切片重跑只会覆盖同一条，
// 不会因为反复同步而累加出虚高的步数。
func IngestSlices(dataDir, dbPath string) (int64, error) {
	if dbPath == "" {
		return 0, nil
	}
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return 0, nil
	}
	db, err := openRW(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if _, err := db.Exec(sliceSchema); err != nil {
		return 0, err
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := ingestSlicesTx(tx, dataDir)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

func ingestSlicesTx(tx *sql.Tx, dataDir string) (int64, error) {
	if _, err := tx.Exec(sliceSchema); err != nil {
		return 0, err
	}

	insert := func(metric string, ts int64, sid string, v float64) (bool, error) {
		if v == 0 {
			return false, nil // 0 步的切片占了绝大多数，不写库能省一大截体积
		}
		if ts <= 0 || v < 0 {
			return false, nil
		}
		d := dateOfMs(msOf(ts))
		if badDate(d) {
			return false, nil
		}
		_, err := tx.Exec(`INSERT INTO step_slices (metric, ts_ms, date, sid, value)
			VALUES (?,?,?,?,?)
			ON CONFLICT(metric, ts_ms, sid) DO UPDATE SET value=excluded.value, date=excluded.date`,
			metric, msOf(ts), d, sid, v)
		if err != nil {
			return false, err
		}
		return true, nil
	}

	var n int64
	if recs, err := readSliceFile(dataDir, "steps.json"); err == nil {
		for _, r := range recs {
			vals := sliceValues(r.Value, "steps", "distance")
			sid := r.SID
			if sid == "" {
				sid = "default"
			}
			if v, ok := vals["steps"]; ok {
				wrote, err := insert("steps", r.Time, sid, v)
				if err != nil {
					return n, err
				}
				if wrote {
					n++
				}
			}
			if v, ok := vals["distance"]; ok {
				wrote, err := insert("distance", r.Time, sid, v)
				if err != nil {
					return n, err
				}
				if wrote {
					n++
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return n, err
	}
	if recs, err := readSliceFile(dataDir, "calories.json"); err == nil {
		for _, r := range recs {
			v, ok := sliceValues(r.Value, "calories")["calories"]
			if !ok {
				continue
			}
			sid := r.SID
			if sid == "" {
				sid = "default"
			}
			wrote, err := insert("calories", r.Time, sid, v)
			if err != nil {
				return n, err
			}
			if wrote {
				n++
			}
		}
	} else if !os.IsNotExist(err) {
		return n, err
	}
	return n, nil
}

// ---------------------------------------------------------------- 查询

func tableExists(db *sql.DB, name string) bool {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// intradayItems 取某天按 30 分钟桶聚合的切片序列，桶跨设备取最大值。
//
// 返回 ok=false 表示这天没有切片（只同步过日汇总），前端据此回落到提示文案，
// 而不是画一排空的零柱子假装有数据。
func (s *Store) intradayItems(metric, d string) ([]map[string]any, bool) {
	db, release := s.lease()
	defer release()
	if db == nil || !tableExists(db, "step_slices") {
		return nil, false
	}
	rows, err := db.Query(`SELECT (ts_ms/?)*? bt, sid, SUM(value) FROM step_slices
		WHERE date=? AND metric=? GROUP BY bt, sid ORDER BY bt`,
		sliceBucketMS, sliceBucketMS, d, metric)
	if err != nil {
		return nil, false
	}
	defer rows.Close()

	perBucket := map[int64]float64{}
	count := 0
	for rows.Next() {
		var bt int64
		var sid string
		var v float64
		if rows.Scan(&bt, &sid, &v) != nil {
			continue
		}
		count++
		if v > perBucket[bt] {
			perBucket[bt] = v
		}
	}
	if count == 0 || len(perBucket) == 0 {
		return nil, false
	}

	start := dayStartMs(d)
	items := make([]map[string]any, 0, 48)
	for i := 0; i < 48; i++ {
		ts := start + int64(i)*sliceBucketMS
		v := round1(perBucket[ts])
		items = append(items, map[string]any{
			"_t": ts, "v": v, "lo": v, "hi": v, "n": 1,
			"from": ts, "to": ts + sliceBucketMS,
		})
	}
	return items, true
}

// sourceDevices 把 daily_summary.source_sids 里的设备 ID 翻成可读名称。
// 读不到就返回空，前端不显示「融合数据源」卡，而不是摆一排看不懂的 hash。
func (s *Store) sourceDevices(d string) []map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return nil
	}
	var raw sql.NullString
	if err := db.QueryRow(`SELECT source_sids FROM daily_summary WHERE date=?`, d).Scan(&raw); err != nil || !raw.Valid {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw.String), &ids); err != nil {
		// 历史数据里有逗号分隔的写法，兜一手
		if strings.TrimSpace(raw.String) == "" {
			return nil
		}
		ids = strings.FieldsFunc(raw.String, func(r rune) bool {
			return r == ',' || r == '[' || r == ']' || r == '"' || r == ' '
		})
	}
	// 切片里出现的设备也算：daily_summary 的 source_sids 由服务端合并结果写入，
	// 偶尔只留下主设备，实际参与计算的还有手机那一路。
	if tableExists(db, "step_slices") {
		if rows, err := db.Query(`SELECT DISTINCT sid FROM step_slices WHERE date=?`, d); err == nil {
			for rows.Next() {
				var sid string
				if rows.Scan(&sid) == nil && sid != "" {
					ids = append(ids, sid)
				}
			}
			rows.Close()
		}
	}

	seen := map[string]bool{}
	out := []map[string]any{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name, kind := deviceName(id)
		out = append(out, map[string]any{"sid": id, "name": name, "kind": kind})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return deviceRank(out[i]["kind"].(string)) < deviceRank(out[j]["kind"].(string))
	})
	return out
}

func deviceRank(kind string) int {
	switch kind {
	case "band":
		return 0
	case "phone":
		return 1
	default:
		return 2
	}
}

// deviceName 设备 ID → 可读名称。
//
// 不猜型号：sid 只是服务端的一串标识，硬写成某个具体手环型号
// 在换了设备之后就是错的，只用能确定的层级来描述。
func deviceName(sid string) (string, string) {
	switch {
	case sid == "" || sid == "default":
		return "未知设备", "other"
	case sid == "xiaomisports_app":
		return "MiHealth Offline", "phone"
	case strings.HasPrefix(sid, "hlth.gen_"):
		return "手机 · 系统健康数据", "phone"
	case strings.HasPrefix(sid, "blt."):
		return "蓝牙穿戴设备", "band"
	case allDigits(sid):
		if len(sid) > 6 {
			return "穿戴设备 " + sid[len(sid)-4:], "band"
		}
		return "穿戴设备 " + sid, "band"
	default:
		if len(sid) > 18 {
			return sid[:18] + "…", "other"
		}
		return sid, "other"
	}
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// dayOverview 「当日概览」四项：步数、距离、活动热量、目标完成度。
func (s *Store) dayOverview(d string, metric string) map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return nil
	}
	var steps sql.NullInt64
	var dist, cal, act sql.NullFloat64
	if err := db.QueryRow(`SELECT steps, distance_m, calories, active_calories
		FROM daily_summary WHERE date=?`, d).Scan(&steps, &dist, &cal, &act); err != nil {
		return nil
	}
	kcal := act.Float64
	if kcal == 0 {
		kcal = cal.Float64
	}
	st := steps.Int64

	target, label, pct := defaultGoals["steps"], "步数完成度", 0.0
	if metric == "calories" {
		target, label = defaultGoals["calories"], "热量完成度"
		pct = 100 * kcal / target
	} else {
		pct = 100 * float64(st) / target
	}
	if pct > 999 {
		pct = 999
	}
	return map[string]any{
		"steps": st, "distance_m": round1(dist.Float64), "calories": round1(kcal),
		"target": target, "goal_label": label, "pct": round1(pct),
	}
}

// sliceSpan 该日切片的时间覆盖范围，用于「数据源」卡片的补充说明。
func (s *Store) sliceSpan(d string) (int64, int64) {
	db, release := s.lease()
	defer release()
	if db == nil || !tableExists(db, "step_slices") {
		return 0, 0
	}
	var a, b sql.NullInt64
	_ = db.QueryRow(`SELECT MIN(ts_ms), MAX(ts_ms) FROM step_slices WHERE date=?`, d).Scan(&a, &b)
	if !a.Valid || !b.Valid {
		return 0, 0
	}
	return a.Int64, b.Int64
}

// sliceSpanText 让前端直接显示「07:12 ~ 22:38 有活动记录」。
func sliceSpanText(a, b int64) string {
	if a == 0 || b == 0 {
		return ""
	}
	f := func(ms int64) string { return time.UnixMilli(ms).In(tz8).Format("15:04") }
	return f(a) + " ~ " + f(b)
}
