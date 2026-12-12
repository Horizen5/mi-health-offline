package dash

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
)

// 与 mifit 落盘的 JSON 记录结构一一对应（只取导入需要的字段）。
type dailyRec struct {
	Date       string   `json:"date"`
	Steps      int      `json:"steps"`
	DistanceM  float64  `json:"distance_m"`
	ActiveKcal float64  `json:"active_kcal"`
	LastSync   string   `json:"last_record_at"`
	SIDs       []string `json:"source_sids"`
}

type sleepSeg struct {
	StartTS int64  `json:"start_ts"`
	EndTS   int64  `json:"end_ts"`
	Stage   string `json:"stage"`
}

type sleepRec struct {
	Date        string         `json:"date"`
	Start       string         `json:"start"`
	End         string         `json:"end"`
	StartTS     int64          `json:"start_ts"`
	EndTS       int64          `json:"end_ts"`
	DurationMin int            `json:"duration_min"`
	AsleepMin   int            `json:"asleep_min"`
	AwakeMin    int            `json:"awake_min"`
	Stages      map[string]int `json:"stages"`
	Segments    []sleepSeg     `json:"segments"`
	StagedMin   int            `json:"staged_min"`
	Score       int            `json:"score"`
	IsNap       bool           `json:"is_nap"`
	Container   bool           `json:"container"`
	SID         string         `json:"sid"`
}

// dailyReportRec 与 mifit.DailyReport 一一对应（官方日汇总）。
type dailyReportRec struct {
	Date          string   `json:"date"`
	Steps         int      `json:"steps"`
	DistanceM     float64  `json:"distance_m"`
	ActiveKcal    float64  `json:"active_kcal"`
	Floors        float64  `json:"floors"`
	AvgHR         int      `json:"avg_hr"`
	MaxHR         int      `json:"max_hr"`
	MinHR         int      `json:"min_hr"`
	RestHR        int      `json:"rest_hr"`
	SpO2Avg       float64  `json:"spo2_avg"`
	StressAvg     float64  `json:"stress_avg"`
	SleepTotalMin float64  `json:"sleep_total_min"`
	SleepDeepMin  float64  `json:"sleep_deep_min"`
	SleepLightMin float64  `json:"sleep_light_min"`
	SleepRemMin   float64  `json:"sleep_rem_min"`
	SleepAwakeMin float64  `json:"sleep_awake_min"`
	SleepScore    int      `json:"sleep_score"`
	SIDs          []string `json:"source_sids"`
	UpdateMS      int64    `json:"update_ms"`
}

type hrRec struct {
	TS  int64 `json:"ts"`
	BPM int   `json:"bpm"`
}

type spo2Rec struct {
	TS   int64 `json:"ts"`
	SpO2 int   `json:"spo2"`
}

type stressRec struct {
	TS    int64  `json:"ts"`
	Score int    `json:"stress"`
	Level string `json:"level"`
}

type workoutRec struct {
	TS          int64   `json:"ts"`
	Start       string  `json:"start"`
	End         string  `json:"end"`
	Type        string  `json:"type"`
	DurationMin int     `json:"duration_min"`
	DistanceM   float64 `json:"distance_m"`
	Calories    float64 `json:"calories"`
	AvgHR       int     `json:"avg_hr"`
	MaxHR       int     `json:"max_hr"`
	Steps       int     `json:"steps"`
	AvgPace     float64 `json:"avg_pace_sec_per_km"`
}

type dataset struct {
	Type      string          `json:"type"`
	Generated string          `json:"generated_at"`
	Count     int             `json:"count"`
	Records   json.RawMessage `json:"records"`
}

func readDataset(dir, name string, out any) error {
	buf, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	var ds dataset
	if err := json.Unmarshal(buf, &ds); err != nil {
		return err
	}
	if len(ds.Records) == 0 {
		return nil
	}
	return json.Unmarshal(ds.Records, out)
}

// minValidDate 早于这一天的记录一律视为脏数据。
// 来历：小米云端多数时间字段是 10 位秒级，早期版本把它当成毫秒喂给
// time.UnixMilli，1.79e9 毫秒 = 1970-01-22，于是库里多出一堆 1970 的记录。
const minValidDate = "2015-01-01"

// msOf 把时间戳统一成毫秒。
// 按用户要求：小于 100000000000（12 位以下）必然是按秒给的，乘 1000；
// 否则已经是毫秒，原样返回。
func msOf(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts < 100_000_000_000 {
		return ts * 1000
	}
	return ts
}

func dateOfMs(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).In(tz8).Format("2006-01-02")
}

// badDate 日期非法或早于 2015 年，整条记录丢弃。
func badDate(d string) bool { return d == "" || d < minValidDate }

// PurgeBadDates 清掉异常记录，返回各表删除条数。
//   - date 早于 2015-01-01（时间戳单位错误那批）
//   - 10 位秒级时间戳残留（ts_ms / session_start_ms / start_ms < 1e11）
//
// 秒级残留会被查询层 start_ms/1000 换算成 1970-01-21，睡眠时间轴起点被拉到
// 1970，真实分段压成一条细线。旧实现在修复归一化之前写进去的那 59 行，光靠
// date 过滤清不掉，必须按数值区间补一刀。
func PurgeBadDates(db *sql.DB) (map[string]int64, error) {
	out := map[string]int64{}
	for _, t := range []string{"daily_summary", "vital_samples", "sleep_stages", "workout_records"} {
		r, err := db.Exec("DELETE FROM "+t+" WHERE date < ?", minValidDate)
		if err != nil {
			return out, err
		}
		n, _ := r.RowsAffected()
		out[t] = n
	}
	secDeletes := []struct{ table, where string }{
		{"vital_samples", "ts_ms < 100000000000"},
		{"sleep_stages", "session_start_ms < 100000000000 OR start_ms < 100000000000 OR end_ms < 100000000000"},
		{"workout_records", "start_ms < 100000000000"},
	}
	for _, d := range secDeletes {
		r, err := db.Exec("DELETE FROM " + d.table + " WHERE " + d.where)
		if err != nil {
			return out, err
		}
		n, _ := r.RowsAffected()
		if n > 0 {
			out[d.table] += n
		}
	}
	return out, nil
}

// CleanupDB 启动时对可写的看板库做一次脏数据清理。
// 文件不存在 / 为空 / 只读都不算错误——外部那份 clean_health.db 不归我们改。
func CleanupDB(path string) (map[string]int64, error) {
	if path == "" {
		return nil, nil
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() == 0 {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil { // 缺表就建，缺表时删除也安全
		return nil, err
	}
	return PurgeBadDates(db)
}

// ImportResult 导入统计。
type ImportResult struct {
	Path        string `json:"path"`
	Daily       int    `json:"daily"`
	Report      int    `json:"report"`
	Vital       int    `json:"vital"`
	Sleep       int    `json:"sleep"`
	Workouts    int    `json:"workouts"`
	Slices      int64  `json:"slices"`
	Purged      int64  `json:"purged"`
	GeneratedAt string `json:"generated_at"`
}

// ImportSynced 把 synced_data/*.json 汇总进 <exeDir>/health.db（看板的数据源）。
// 反复同步只做 upsert，不会重复膨胀。
func ImportSynced(dataDir, dbPath string) (ImportResult, error) {
	res := ImportResult{Path: dbPath, GeneratedAt: time.Now().Format(time.RFC3339)}
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return res, fmt.Errorf("未找到同步数据目录")
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return res, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		return res, err
	}
	// 入库前先把历史遗留的 1970 脏数据清掉，避免和本次正确时间戳并存
	if purged, err := PurgeBadDates(db); err != nil {
		return res, err
	} else if n := purged["vital_samples"] + purged["daily_summary"] + purged["sleep_stages"] + purged["workout_records"]; n > 0 {
		res.Purged = n
	}

	tx, err := db.Begin()
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UnixMilli()

	// ---- 日汇总（步数 / 距离 / 活动热量）——原始切片聚合的兜底路径
	// 官方日汇总覆盖到的日期会在事务末尾整行覆盖，这里的值只对「官方没给」的
	// 日期生效。切片聚合本身已按 30 分钟桶跨设备取最大，不再重复累加。
	var daily []dailyRec
	if err := readDataset(dataDir, "daily_activity.json", &daily); err == nil {
		for _, r := range daily {
			if badDate(r.Date) {
				continue
			}
			start := dayStartMs(r.Date)
			_, err := tx.Exec(`INSERT INTO daily_summary
				(date, day_start_ms, steps, distance_m, calories, active_calories, source_sids, updated_at_ms)
				VALUES (?,?,?,?,?,?,?,?)
				ON CONFLICT(date) DO UPDATE SET
				  steps=excluded.steps, distance_m=excluded.distance_m,
				  calories=excluded.calories, active_calories=excluded.active_calories,
				  source_sids=COALESCE(excluded.source_sids, daily_summary.source_sids),
				  updated_at_ms=excluded.updated_at_ms`,
				r.Date, start, r.Steps, r.DistanceM, r.ActiveKcal, r.ActiveKcal, sidsJSON(r.SIDs), now)
			if err != nil {
				return res, err
			}
			res.Daily++
		}
	}

	// ---- 体征采样：心率 / 静息心率 / 血氧 / 压力
	// 统一归一成毫秒再算日期，否则 10 位秒级时间戳会被当成 1970 年。
	insertVital := func(metric string, ts int64, val float64) error {
		vms := msOf(ts)
		if vms <= 0 {
			return nil
		}
		d := dateOfMs(vms)
		if badDate(d) {
			return nil
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO vital_samples
			(date, ts_ms, metric_type, value, source_key, sid) VALUES (?,?,?,?,?,?)`,
			d, vms, metric, val, "cloud_sync", "")
		if err == nil {
			res.Vital++
		}
		return err
	}

	var hrs []hrRec
	if err := readDataset(dataDir, "heart_rate.json", &hrs); err == nil {
		for _, r := range hrs {
			if r.BPM <= 0 {
				continue
			}
			if err := insertVital("heart_rate", r.TS, float64(r.BPM)); err != nil {
				return res, err
			}
		}
	}
	var restHR []hrRec
	if err := readDataset(dataDir, "resting_heart_rate.json", &restHR); err == nil {
		perDay := map[string][]int{}
		for _, r := range restHR {
			if r.BPM <= 0 {
				continue
			}
			if err := insertVital("resting_heart_rate", r.TS, float64(r.BPM)); err != nil {
				return res, err
			}
			d := dateOfMs(msOf(r.TS))
			if badDate(d) {
				continue
			}
			perDay[d] = append(perDay[d], r.BPM)
		}
		for d, vals := range perDay {
			avg := avgInt(vals)
			if _, err := tx.Exec(`UPDATE daily_summary SET rest_hr=? WHERE date=?`, avg, d); err != nil {
				return res, err
			}
		}
	}
	var spo2s []spo2Rec
	if err := readDataset(dataDir, "spo2.json", &spo2s); err == nil {
		perDay := map[string][]int{}
		for _, r := range spo2s {
			if r.SpO2 <= 0 {
				continue
			}
			if err := insertVital("spo2", r.TS, float64(r.SpO2)); err != nil {
				return res, err
			}
			d := dateOfMs(msOf(r.TS))
			if badDate(d) {
				continue
			}
			perDay[d] = append(perDay[d], r.SpO2)
		}
		for d, vals := range perDay {
			if _, err := tx.Exec(`UPDATE daily_summary SET spo2_avg=? WHERE date=?`, round1(avgInt(vals)), d); err != nil {
				return res, err
			}
		}
	}
	var sts []stressRec
	if err := readDataset(dataDir, "stress.json", &sts); err == nil {
		perDay := map[string][]int{}
		for _, r := range sts {
			if r.Score < 0 {
				continue
			}
			if err := insertVital("stress", r.TS, float64(r.Score)); err != nil {
				return res, err
			}
			d := dateOfMs(msOf(r.TS))
			if badDate(d) {
				continue
			}
			perDay[d] = append(perDay[d], r.Score)
		}
		for d, vals := range perDay {
			if _, err := tx.Exec(`UPDATE daily_summary SET stress_avg=? WHERE date=?`, round1(avgInt(vals)), d); err != nil {
				return res, err
			}
		}
	}

	// ---- 睡眠：每晚上面已经择优合并（PickBestSleep），这里按日期先清后写，
	// 避免上一次同步留下的旧行（尤其是秒级时间戳那批）和新数据并存。
	var sleeps []sleepRec
	if err := readDataset(dataDir, "sleep.json", &sleeps); err == nil {
		for _, r := range sleeps {
			startMs, endMs := msOf(r.StartTS), msOf(r.EndTS)
			if badDate(r.Date) || r.IsNap || startMs <= 0 || endMs <= startMs {
				continue
			}
			if _, err := tx.Exec(`DELETE FROM sleep_stages WHERE date=?`, r.Date); err != nil {
				return res, err
			}
			deep := float64(r.Stages["deep"])
			light := float64(r.Stages["light"])
			rem := float64(r.Stages["rem"])
			awake := float64(r.Stages["awake"])
			if r.AsleepMin > 0 && deep+light+rem == 0 {
				light = float64(r.AsleepMin)
			}
			total := float64(r.DurationMin)
			if total <= 0 {
				total = deep + light + rem + awake
			}
			key := fmt.Sprintf("sync-%d", startMs)

			inserted := 0
			for _, seg := range r.Segments {
				sms, ems := msOf(seg.StartTS), msOf(seg.EndTS)
				if sms <= 0 || ems <= sms || seg.Stage == "" {
					continue
				}
				mins := float64(ems-sms) / 60000
				if mins <= 0 {
					continue
				}
				if _, err := tx.Exec(`INSERT OR REPLACE INTO sleep_stages
					(date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid)
					VALUES (?,?,?,?,?,?,?,?,?)`,
					r.Date, startMs, endMs, seg.Stage, sms, ems, mins, key, r.SID); err != nil {
					return res, err
				}
				inserted++
			}
			if inserted == 0 {
				// 只有整段容器（手环那台）的夜晚：写一条 unclassified 块，
				// 时间轴不空，但不会被算进 deep/light/rem/awake。
				if _, err := tx.Exec(`INSERT OR REPLACE INTO sleep_stages
					(date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid)
					VALUES (?,?,?,?,?,?,?,?,?)`,
					r.Date, startMs, endMs, "unclassified", startMs, endMs, total, key, r.SID); err != nil {
					return res, err
				}
			}
			res.Sleep++
			_, err := tx.Exec(`INSERT INTO daily_summary
				(date, day_start_ms, sleep_total_min, sleep_deep_min, sleep_light_min,
				 sleep_rem_min, sleep_awake_min, sleep_score, updated_at_ms)
				VALUES (?,?,?,?,?,?,?,?,?)
				ON CONFLICT(date) DO UPDATE SET
				  sleep_total_min=excluded.sleep_total_min,
				  sleep_deep_min=excluded.sleep_deep_min,
				  sleep_light_min=excluded.sleep_light_min,
				  sleep_rem_min=excluded.sleep_rem_min,
				  sleep_awake_min=excluded.sleep_awake_min,
				  sleep_score=CASE WHEN excluded.sleep_score > 0
				                   THEN excluded.sleep_score ELSE daily_summary.sleep_score END`,
				r.Date, dayStartMs(r.Date), total, deep, light, rem, awake, r.Score, now)
			if err != nil {
				return res, err
			}
		}
	}

	// ---- 运动记录
	var works []workoutRec
	if err := readDataset(dataDir, "workouts.json", &works); err == nil {
		for _, r := range works {
			startMs := msOf(r.TS)
			if startMs <= 0 {
				continue
			}
			d := dateOfMs(startMs)
			if badDate(d) {
				continue
			}
			durS := r.DurationMin * 60
			endMs := startMs + int64(durS)*1000
			// 历史底座导出的运动记录带有真实设备 sid，而云端拉取的 workouts.json 含空 sid；
			// 若同 (sport_key, start_ms) 已有带 sid 的记录，原地更新而不重复插入。
			var existID int64
			if tx.QueryRow(`SELECT id FROM workout_records WHERE sport_key=? AND start_ms=? LIMIT 1`,
				r.Type, startMs).Scan(&existID) == nil && existID > 0 {
				if _, err := tx.Exec(`UPDATE workout_records
					SET date=?, end_ms=?, duration_s=?, distance_m=?, calories=?, avg_hr=?, max_hr=?, steps=?, avg_pace=?
					WHERE id=?`,
					d, endMs, durS, r.DistanceM, r.Calories, r.AvgHR, r.MaxHR, r.Steps, r.AvgPace, existID); err != nil {
					return res, err
				}
			} else {
				_, err := tx.Exec(`INSERT OR REPLACE INTO workout_records
					(date, sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
					 avg_hr, max_hr, steps, avg_pace, sid)
					VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
					d, r.Type, "", startMs, endMs, durS, r.DistanceM, r.Calories,
					r.AvgHR, r.MaxHR, r.Steps, r.AvgPace, "")
				if err != nil {
					return res, err
				}
			}
			res.Workouts++
		}
	}

	// ---- 心率日聚合（avg/max/min）—— 只是兜底，官方日汇总会在下面整行覆盖
	// 用一次 GROUP BY 落到临时表再回填。旧写法是三个按日期相关的子查询，
	// 历史库有 200 万条采样时等于每行都全表扫一遍，能跑好几分钟。
	if _, err := tx.Exec(`DROP TABLE IF EXISTS temp.hr_day`); err != nil {
		return res, err
	}
	if _, err := tx.Exec(`CREATE TEMP TABLE hr_day AS
		SELECT date,
		  CAST(ROUND(AVG(value)) AS INTEGER) avg_hr,
		  CAST(MAX(value) AS INTEGER) max_hr,
		  CAST(MIN(value) AS INTEGER) min_hr
		FROM vital_samples WHERE metric_type='heart_rate' GROUP BY date`); err != nil {
		return res, err
	}
	if _, err := tx.Exec(`UPDATE daily_summary SET
		  avg_hr = (SELECT avg_hr FROM hr_day WHERE hr_day.date = daily_summary.date),
		  max_hr = (SELECT max_hr FROM hr_day WHERE hr_day.date = daily_summary.date),
		  min_hr = (SELECT min_hr FROM hr_day WHERE hr_day.date = daily_summary.date)
		WHERE date IN (SELECT date FROM hr_day)`); err != nil {
		return res, err
	}
	_, _ = tx.Exec(`DROP TABLE temp.hr_day`)

	// ---- 官方日汇总：整行覆盖，是 daily_summary 的最终口径
	// 手机 + 手环已由服务端合并，source_sids 记录参与合并的设备。
	// 这一步必须放在最后：心率聚合、切片聚合都只是没有官方数据时的兜底。
	var reports []dailyReportRec
	if err := readDataset(dataDir, "daily_report.json", &reports); err == nil {
		for _, r := range reports {
			if badDate(r.Date) {
				continue
			}
			kcal := r.ActiveKcal
			_, err := tx.Exec(`INSERT INTO daily_summary
				(date, day_start_ms, steps, distance_m, floors, calories, active_calories,
				 rest_hr, avg_hr, max_hr, min_hr, spo2_avg, stress_avg,
				 sleep_total_min, sleep_deep_min, sleep_light_min, sleep_rem_min, sleep_awake_min,
				 sleep_score, source_sids, updated_at_ms)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
				ON CONFLICT(date) DO UPDATE SET
				  steps=excluded.steps,
				  distance_m=excluded.distance_m,
				  floors=COALESCE(excluded.floors, daily_summary.floors),
				  calories=excluded.calories,
				  active_calories=excluded.active_calories,
				  rest_hr=COALESCE(excluded.rest_hr, daily_summary.rest_hr),
				  avg_hr=COALESCE(excluded.avg_hr, daily_summary.avg_hr),
				  max_hr=COALESCE(excluded.max_hr, daily_summary.max_hr),
				  min_hr=COALESCE(excluded.min_hr, daily_summary.min_hr),
				  spo2_avg=COALESCE(excluded.spo2_avg, daily_summary.spo2_avg),
				  stress_avg=COALESCE(excluded.stress_avg, daily_summary.stress_avg),
				  sleep_total_min=COALESCE(excluded.sleep_total_min, daily_summary.sleep_total_min),
				  sleep_deep_min=COALESCE(excluded.sleep_deep_min, daily_summary.sleep_deep_min),
				  sleep_light_min=COALESCE(excluded.sleep_light_min, daily_summary.sleep_light_min),
				  sleep_rem_min=COALESCE(excluded.sleep_rem_min, daily_summary.sleep_rem_min),
				  sleep_awake_min=COALESCE(excluded.sleep_awake_min, daily_summary.sleep_awake_min),
				  sleep_score=COALESCE(excluded.sleep_score, daily_summary.sleep_score),
				  source_sids=COALESCE(excluded.source_sids, daily_summary.source_sids),
				  updated_at_ms=excluded.updated_at_ms`,
				r.Date, dayStartMs(r.Date), nullInt(r.Steps), nullFloat(r.DistanceM),
				nullFloat(r.Floors), nullFloat(kcal), nullFloat(kcal),
				nullInt(r.RestHR), nullInt(r.AvgHR), nullInt(r.MaxHR), nullInt(r.MinHR),
				nullFloat(r.SpO2Avg), nullFloat(r.StressAvg),
				nullFloat(r.SleepTotalMin), nullFloat(r.SleepDeepMin), nullFloat(r.SleepLightMin),
				nullFloat(r.SleepRemMin), nullFloat(r.SleepAwakeMin), nullInt(r.SleepScore),
				sidsJSON(r.SIDs), now)
			if err != nil {
				return res, err
			}
			res.Report++
		}
	}

	// 时段切片：步数 / 活动热量的日视图靠它画 00:00 ~ 24:00 的分布。
	// 同一份切片按 (metric, ts_ms, sid) upsert，反复同步不会累加。
	if n, err := ingestSlicesTx(tx, dataDir); err != nil {
		return res, err
	} else {
		res.Slices = n
	}

	if _, err := tx.Exec(`INSERT OR REPLACE INTO etl_meta(key, value) VALUES
		('last_sync', ?), ('last_sync_ms', ?)`, res.GeneratedAt, fmt.Sprint(now)); err != nil {
		return res, err
	}

	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// nullInt / nullFloat 用 0 表示「官方没给这一项」，落库为 NULL，
// 免得把 base 库已有的值覆盖成 0（睡眠评分、静息心率这类经常缺）。
func nullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func nullFloat(v float64) any {
	if v == 0 {
		return nil
	}
	return v
}

// sidsJSON 把设备列表写成 JSON 文本；空列表给 NULL，保留库里的旧值。
func sidsJSON(sids []string) any {
	if len(sids) == 0 {
		return nil
	}
	buf, err := json.Marshal(sids)
	if err != nil {
		return nil
	}
	return string(buf)
}

func avgInt(vals []int) float64 {
	if len(vals) == 0 {
		return 0
	}
	sum := 0
	for _, v := range vals {
		sum += v
	}
	return math.Round(float64(sum) / float64(len(vals)))
}
