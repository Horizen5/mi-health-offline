package dash

import (
	"database/sql"
	"math"
	"time"
)

// METRIC_FIELD 体征指标 -> 前端字段名。
var metricField = map[string]string{
	"heart_rate":         "bpm",
	"resting_heart_rate": "bpm",
	"spo2":               "spo2",
	"stress":             "stress",
}

var stageToState = map[string]int{"deep": 2, "light": 3, "rem": 4, "awake": 5, "unclassified": 3}

var defaultGoals = map[string]float64{"steps": 10000, "calories": 300, "distance_km": 5.0, "floors": 10}

var officialColors = map[string]any{
	"step":       map[string]string{"value": "#86E54B", "token": "health_step_chart_color"},
	"heart_rate": map[string]string{"value": "#F03E3E", "token": "health_hrm_chart"},
	"sleep":      map[string]string{"value": "#C1ACFF", "token": "fitness_sleep_title"},
	"spo2":       map[string]string{"value": "#09D2DF", "token": "health_sleep_detail_spo2_line_color"},
}

func f64OrNil(v sql.NullFloat64) any {
	if !v.Valid {
		return nil
	}
	return v.Float64
}

func i64OrNil(v sql.NullInt64) any {
	if !v.Valid {
		return nil
	}
	return v.Int64
}

// Health 对应 GET /api/health。
// 全表计数在这里才真正去算（前端渲染完成后异步请求），并缓存给后续调用。
func (s *Store) Health() map[string]any {
	m := s.getMeta()
	if m == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	counts, rows := s.EnsureCounts()
	if counts == nil {
		counts = map[string]int64{}
	}
	dates := make([]string, 0, len(m.Dates))
	for i := len(m.Dates) - 1; i >= 0; i-- { // 新 -> 旧
		dates = append(dates, m.Dates[i])
	}
	return map[string]any{
		"ok":                true,
		"mode":              "db",
		"offline":           s.empty,
		"auth":              "ok",
		"db":                m.DBPath,
		"db_name":           m.DBName,
		"db_size":           m.DBSize,
		"rows":              rows,
		"counts":            counts,
		"host":              "wails (in-process, no network)",
		"cuser_id":          m.UserID,
		"latest_daily_date": m.LatestDaily,
		"latest_vital_date": m.LatestVital,
		"latest_sleep_date": m.LatestSleep,
		"default_date":      m.DefaultDate,
		"dates":             dates,
		"colors":            officialColors,
		"server_time":       time.Now().In(tz8).Format("2006-01-02 15:04:05"),
	}
}

// Overview 对应 GET /api/overview。
func (s *Store) Overview(date string) map[string]any {
	d := s.PickDate(date)
	t0, t1 := dayStartMs(d), dayEndMs(d)
	// 睡眠单独先取：它自己借连接，不能嵌套在外层租约里（会跟 Reload 抢锁）
	sleepLast := s.SleepNight(d)
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}

	var (
		steps, restHR, avgHR, maxHR, minHR    sql.NullInt64
		calories, activeCal, distance, floors sql.NullFloat64
	)
	hasCur := false
	err := db.QueryRow(`SELECT steps, COALESCE(calories,0), COALESCE(active_calories,0),
		COALESCE(distance_m,0), COALESCE(floors,0), rest_hr, avg_hr, max_hr, min_hr
		FROM daily_summary WHERE date=?`, d).
		Scan(&steps, &calories, &activeCal, &distance, &floors, &restHR, &avgHR, &maxHR, &minHR)
	hasCur = err == nil

	var prevSteps sql.NullInt64
	var prevCal sql.NullFloat64
	_ = db.QueryRow(`SELECT steps, COALESCE(calories,0) FROM daily_summary
		WHERE date < ? ORDER BY date DESC LIMIT 1`, d).Scan(&prevSteps, &prevCal)

	var weekAvg sql.NullFloat64
	_ = db.QueryRow(`SELECT AVG(steps) FROM (SELECT steps FROM daily_summary
		WHERE date <= ? AND steps > 0 ORDER BY date DESC LIMIT 7)`, d).Scan(&weekAvg)

	var hrLast sql.NullFloat64
	_ = db.QueryRow(`SELECT value FROM vital_samples WHERE metric_type='heart_rate'
		AND ts_ms BETWEEN ? AND ? ORDER BY ts_ms DESC LIMIT 1`, t0, t1).Scan(&hrLast)

	var hrMin, hrMax sql.NullFloat64
	var hrN int64
	_ = db.QueryRow(`SELECT MIN(value), MAX(value), COUNT(*) FROM vital_samples
		WHERE metric_type='heart_rate' AND ts_ms BETWEEN ? AND ?`, t0, t1).Scan(&hrMin, &hrMax, &hrN)

	var spo2Last, spo2Min sql.NullFloat64
	_ = db.QueryRow(`SELECT value FROM vital_samples WHERE metric_type='spo2'
		AND ts_ms BETWEEN ? AND ? ORDER BY ts_ms DESC LIMIT 1`, t0, t1).Scan(&spo2Last)
	_ = db.QueryRow(`SELECT MIN(value) FROM vital_samples WHERE metric_type='spo2'
		AND ts_ms BETWEEN ? AND ?`, t0, t1).Scan(&spo2Min)

	var vitalN int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM vital_samples WHERE ts_ms BETWEEN ? AND ?`, t0, t1).Scan(&vitalN)

	out := map[string]any{
		"ok":              true,
		"ts":              time.Now().UnixMilli(),
		"source":          "db",
		"date":            d,
		"day_start_ms":    t0,
		"today_start":     t0,
		"steps_today":     0,
		"calories_today":  0,
		"active_calories": 0,
		"distance_today":  0,
		"floors_today":    0,
		"steps_prev":      i64OrNil(prevSteps),
		"calories_prev":   nil,
		"steps_7d_avg":    0,
		"rest_hr":         nil,
		"avg_hr":          nil,
		"max_hr":          nil,
		"min_hr":          nil,
		"hr_last":         nil,
		"hr_min":          nil,
		"hr_max":          nil,
		"spo2_last":       nil,
		"spo2_min":        nil,
		"vital_count":     vitalN,
		"counts":          map[string]any{"vital": vitalN},
	}
	if prevCal.Valid {
		out["calories_prev"] = round1(prevCal.Float64)
	}
	if weekAvg.Valid {
		out["steps_7d_avg"] = int64(math.Round(weekAvg.Float64))
	}
	if hasCur {
		if steps.Valid {
			out["steps_today"] = steps.Int64
		}
		out["calories_today"] = round1(calories.Float64)
		out["active_calories"] = round1(activeCal.Float64)
		out["distance_today"] = round1(distance.Float64)
		out["floors_today"] = round1(floors.Float64)
		out["rest_hr"] = i64OrNil(restHR)
		out["avg_hr"] = i64OrNil(avgHR)
		out["max_hr"] = i64OrNil(maxHR)
		out["min_hr"] = i64OrNil(minHR)
	}
	if hrLast.Valid {
		out["hr_last"] = int64(hrLast.Float64)
	}
	if hrN > 0 {
		out["hr_min"] = int64(hrMin.Float64)
		out["hr_max"] = int64(hrMax.Float64)
	}
	if spo2Last.Valid {
		out["spo2_last"] = int64(math.Round(spo2Last.Float64))
	}
	if spo2Min.Valid {
		out["spo2_min"] = int64(math.Round(spo2Min.Float64))
	}
	out["sleep_last"] = sleepLast
	return out
}

// SleepNight 组装某一「醒来日」的睡眠对象（时长=分钟，时间戳=秒）。
func (s *Store) SleepNight(d string) map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return nil
	}
	return sleepNightWithDB(db, d)
}

func sleepNightWithDB(db *sql.DB, d string) map[string]any {
	var (
		minStart, maxEnd, deep, light, rem, awake sql.NullFloat64
		n                                         int64
	)
	err := db.QueryRow(`SELECT MIN(session_start_ms), MAX(session_end_ms),
		SUM(CASE WHEN stage='deep' THEN duration_min END),
		SUM(CASE WHEN stage='light' THEN duration_min END),
		SUM(CASE WHEN stage='rem' THEN duration_min END),
		SUM(CASE WHEN stage='awake' THEN duration_min END),
		COUNT(*) FROM sleep_stages WHERE date=?`, d).
		Scan(&minStart, &maxEnd, &deep, &light, &rem, &awake, &n)
	if err != nil || n == 0 || !minStart.Valid {
		return nil
	}

	var totMin, dMin, lMin, rMin, aMin sql.NullFloat64
	var score, restHR, avgHR sql.NullInt64
	hasDaily := db.QueryRow(`SELECT sleep_total_min, sleep_deep_min, sleep_light_min,
		sleep_rem_min, sleep_awake_min, sleep_score, rest_hr, avg_hr
		FROM daily_summary WHERE date=?`, d).
		Scan(&totMin, &dMin, &lMin, &rMin, &aMin, &score, &restHR, &avgHR) == nil

	pick := func(official sql.NullFloat64, stageSum sql.NullFloat64) float64 {
		if hasDaily && official.Valid && official.Float64 > 0 {
			return round1(official.Float64)
		}
		if stageSum.Valid {
			return round1(stageSum.Float64)
		}
		return 0
	}
	dv := pick(dMin, deep)
	lv := pick(lMin, light)
	rv := pick(rMin, rem)
	av := pick(aMin, awake)

	total := round1(dv + lv + rv + av)
	if hasDaily && totMin.Valid && totMin.Float64 > 0 {
		total = round1(totMin.Float64)
	}

	items := []map[string]any{}
	rows, err := db.Query(`SELECT start_ms, end_ms, stage, duration_min FROM sleep_stages
		WHERE date=? AND end_ms > start_ms ORDER BY start_ms`, d)
	if err == nil {
		for rows.Next() {
			var start, end int64
			var stage string
			var dur float64
			if rows.Scan(&start, &end, &stage, &dur) == nil {
				st, ok := stageToState[stage]
				if !ok {
					st = 3
				}
				items = append(items, map[string]any{
					"start_time": start / 1000,
					"end_time":   end / 1000,
					"state":      st,
					"stage":      stage,
					"min":        round1(dur),
				})
			}
		}
		rows.Close()
	}

	out := map[string]any{
		"date":                 d,
		"bedtime":              int64(minStart.Float64) / 1000,
		"device_wake_up_time":  int64(maxEnd.Float64) / 1000,
		"sleep_total_duration": total,
		"sleep_deep_duration":  dv,
		"sleep_light_duration": lv,
		"sleep_rem_duration":   rv,
		"sleep_awake_duration": av,
		"sleep_score":          nil,
		"avg_hr":               nil,
		"rest_hr":              nil,
		"items":                items,
	}
	if hasDaily {
		out["sleep_score"] = i64OrNil(score)
		out["avg_hr"] = i64OrNil(avgHR)
		out["rest_hr"] = i64OrNil(restHR)
	}
	return out
}

// SeriesSteps 对应 GET /api/series/steps。
func (s *Store) SeriesSteps(date string, days int) map[string]any {
	d := s.PickDate(date)
	if days < 1 {
		days = 1
	}
	if days > 400 {
		days = 400
	}
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	rows, err := db.Query(`SELECT date, steps, COALESCE(calories,0), COALESCE(active_calories,0),
		COALESCE(distance_m,0), COALESCE(floors,0) FROM daily_summary
		WHERE date <= ? ORDER BY date DESC LIMIT ?`, d, days)
	items := []map[string]any{}
	if err == nil {
		for rows.Next() {
			var date string
			var steps sql.NullInt64
			var cal, act, dist, fl float64
			if rows.Scan(&date, &steps, &cal, &act, &dist, &fl) == nil {
				var st int64
				if steps.Valid {
					st = steps.Int64
				}
				items = append(items, map[string]any{
					"_t":              dayStartMs(date),
					"date":            date,
					"steps":           st,
					"calories":        round1(cal),
					"active_calories": round1(act),
					"distance_m":      round1(dist),
					"floors":          round1(fl),
				})
			}
		}
		rows.Close()
	}
	// 反转成时间正序
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return map[string]any{"ok": true, "key": "steps", "source": "db", "items": items}
}

func bucketFor(hours float64) int64 {
	switch {
	case hours <= 24:
		return 5 * 60_000
	case hours <= 72:
		return 15 * 60_000
	case hours <= 168:
		return 30 * 60_000
	case hours <= 720:
		return 2 * 3_600_000
	default:
		return 6 * 3_600_000
	}
}

// SeriesVital 对应 GET /api/series/{heart_rate|resting_heart_rate|spo2|stress}。
func (s *Store) SeriesVital(date, metric string, hours float64) map[string]any {
	field, okField := metricField[metric]
	if !okField {
		return map[string]any{"ok": true, "key": metric, "items": []any{}, "source": "db",
			"note": "离线预览版不含该指标"}
	}
	d := s.PickDate(date)
	if hours <= 0 {
		hours = 24
	}
	if hours < 1 {
		hours = 1
	}
	if hours > 24*400 {
		hours = 24 * 400
	}
	end := dayEndMs(d)
	start := end - int64(hours*3_600_000)
	b := bucketFor(hours)

	q := `SELECT (ts_ms / ?) * ? AS bt, AVG(value) AS avg_v, MIN(value) AS min_v,
		MAX(value) AS max_v, COUNT(*) AS n FROM vital_samples
		WHERE metric_type = ? AND ts_ms BETWEEN ? AND ?
		GROUP BY bt ORDER BY bt`
	items := []map[string]any{}
	sumN := int64(0)
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	if rows, err := db.Query(q, b, b, metric, start, end); err == nil {
		for rows.Next() {
			var bt int64
			var avgV float64
			var minV, maxV sql.NullFloat64
			var n int64
			if rows.Scan(&bt, &avgV, &minV, &maxV, &n) == nil {
				var val any = round1(avgV)
				if field == "stress" {
					val = int64(math.Round(avgV))
				}
				items = append(items, map[string]any{
					"_t":  bt + b/2,
					field: val,
					"_n":  n,
				})
				sumN += n
			}
		}
		rows.Close()
	}
	return map[string]any{
		"ok": true, "key": metric, "source": "db", "items": items,
		"bucket_ms": b, "from": start, "to": end,
		"range": map[string]any{"sum_n": sumN},
	}
}

// SeriesSleep 对应 GET /api/series/sleep。
func (s *Store) SeriesSleep(date string, n int) map[string]any {
	d := s.PickDate(date)
	if n < 1 {
		n = 1
	}
	if n > 60 {
		n = 60
	}
	dates := []string{}
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	if rows, err := db.Query(`SELECT DISTINCT date FROM sleep_stages
		WHERE date >= ? AND date <= ? ORDER BY date DESC LIMIT ?`, minValidDate, d, n); err == nil {
		for rows.Next() {
			var x string
			if rows.Scan(&x) == nil {
				dates = append(dates, x)
			}
		}
		rows.Close()
	}
	for i, j := 0, len(dates)-1; i < j; i, j = i+1, j-1 {
		dates[i], dates[j] = dates[j], dates[i]
	}
	items := []any{}
	for _, x := range dates {
		if night := sleepNightWithDB(db, x); night != nil {
			items = append(items, night)
		}
	}
	return map[string]any{"ok": true, "key": "sleep", "source": "db", "items": items}
}

// DailyGoals 对应 GET /api/daily_goals。
func (s *Store) DailyGoals(date string) map[string]any {
	d := s.PickDate(date)
	var steps sql.NullInt64
	var cal, dist, floors sql.NullFloat64
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	_ = db.QueryRow(`SELECT steps, COALESCE(calories,0), COALESCE(distance_m,0),
		COALESCE(floors,0) FROM daily_summary WHERE date=?`, d).
		Scan(&steps, &cal, &dist, &floors)

	var st int64
	if steps.Valid {
		st = steps.Int64
	}
	goals := map[string]any{
		"steps":       map[string]any{"achieved": st, "target": defaultGoals["steps"]},
		"calories":    map[string]any{"achieved": round1(cal.Float64), "target": defaultGoals["calories"]},
		"distance_km": map[string]any{"achieved": round2(dist.Float64 / 1000), "target": defaultGoals["distance_km"]},
		"floors":      map[string]any{"achieved": round1(floors.Float64), "target": defaultGoals["floors"]},
	}
	return map[string]any{"ok": true, "count": 1, "items": []map[string]any{{
		"time": dayStartMs(d), "date": d, "goals": goals,
	}}}
}

// SportRecords 对应 GET /api/sport_records。
func (s *Store) SportRecords(date string, days int, sportType string) map[string]any {
	d := s.PickDate(date)
	if days < 1 {
		days = 60
	}
	if days > 4000 {
		days = 4000
	}
	stype := sportType
	end := dayEndMs(d)
	start := end - int64(days)*dayMS

	q := `SELECT sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
		avg_hr, max_hr, min_hr, steps, avg_pace, avg_speed, train_effect
		FROM workout_records WHERE start_ms BETWEEN ? AND ?`
	args := []any{start, end}
	if stype != "" {
		q += " AND sport_key = ?"
		args = append(args, stype)
	}
	q += " ORDER BY start_ms DESC LIMIT 500"

	items := []map[string]any{}
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	if rows, err := db.Query(q, args...); err == nil {
		for rows.Next() {
			var key string
			var category sql.NullString
			var startMs int64
			var endMs, durS, steps sql.NullInt64
			var dist, cal, pace, speed, effect sql.NullFloat64
			var avgHR, maxHR, minHR sql.NullInt64
			if rows.Scan(&key, &category, &startMs, &endMs, &durS, &dist, &cal,
				&avgHR, &maxHR, &minHR, &steps, &pace, &speed, &effect) == nil {
				var endSec any
				if endMs.Valid {
					endSec = endMs.Int64 / 1000
				}
				var distV any = 0
				if dist.Valid && dist.Float64 != 0 {
					distV = round1(dist.Float64)
				}
				item := map[string]any{
					"_key":         key,
					"_t":           startMs / 1000,
					"start_time":   startMs / 1000,
					"end_time":     endSec,
					"duration":     int64(0),
					"distance":     distV,
					"calories":     round1(cal.Float64),
					"avg_hrm":      i64OrNil(avgHR),
					"max_hrm":      i64OrNil(maxHR),
					"min_hrm":      i64OrNil(minHR),
					"steps":        i64OrNil(steps),
					"avg_pace":     nil,
					"avg_speed":    nil,
					"train_effect": nil,
					"category":     nil,
				}
				if durS.Valid {
					item["duration"] = durS.Int64
				}
				if pace.Valid && pace.Float64 != 0 {
					item["avg_pace"] = round1(pace.Float64)
				}
				if speed.Valid && speed.Float64 != 0 {
					item["avg_speed"] = round2(speed.Float64)
				}
				if effect.Valid && effect.Float64 != 0 {
					item["train_effect"] = round1(effect.Float64)
				}
				if category.Valid {
					item["category"] = category.String
				}
				items = append(items, item)
			}
		}
		rows.Close()
	}
	var typeOut any
	if stype != "" {
		typeOut = stype
	}
	return map[string]any{"ok": true, "source": "db", "items": items, "type": typeOut, "days": days}
}

// SportTypes 对应 GET /api/sport_types。
func (s *Store) SportTypes() map[string]any {
	types := []map[string]any{}
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	if rows, err := db.Query(`SELECT sport_key, COUNT(*) n FROM workout_records
		GROUP BY 1 ORDER BY n DESC`); err == nil {
		for rows.Next() {
			var k string
			var n int64
			if rows.Scan(&k, &n) == nil {
				types = append(types, map[string]any{"key": k, "count": n})
			}
		}
		rows.Close()
	}
	return map[string]any{"ok": true, "types": types, "sources": []string{"db"}}
}

// CalendarDates 对应 GET /api/calendar/dates。
func (s *Store) CalendarDates() map[string]any {
	idx := s.getCal()
	m := s.getMeta()
	if idx == nil || m == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	var minDate, maxDate any
	if idx.MinDate != "" {
		minDate = idx.MinDate
	}
	if idx.MaxDate != "" {
		maxDate = idx.MaxDate
	}
	return map[string]any{
		"ok":           true,
		"source":       "db",
		"dates":        idx.Dates,
		"min_date":     minDate,
		"max_date":     maxDate,
		"total_dates":  idx.TotalDates,
		"default_date": m.DefaultDate,
		"built_at":     idx.BuiltAt,
	}
}
