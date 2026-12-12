package dash

// 指标详情页（首页卡片下钻）的数据聚合。
//
// 一个接口把「四档粒度 + 极值 + 关联指标 + 原始明细 + 叠加对比」全给出来，
// 前端只负责画，不再自己算统计——前端算一遍等于在弱线程上重扫一次数据。

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"
)

type metricDef struct {
	Key   string // 接口用的 key
	Label string
	Unit  string
	Daily bool   // 数据来自 daily_summary（按天）而不是 vital_samples（按采样）
	Agg   string // sum / avg
}

var metricDefs = map[string]metricDef{
	"steps":    {"steps", "步数", "步", true, "sum"},
	"calories": {"calories", "活动热量", "kcal", true, "sum"},
	// 距离与楼层是「当日目标」里的另外两个环，指标本身就在 daily_summary 里，
	// 给它们各补一条详情定义，四个环才都能点开。
	"distance":   {"distance", "距离", "km", true, "sum"},
	"floors":     {"floors", "楼层", "层", true, "sum"},
	"rest_hr":    {"rest_hr", "静息心率", "bpm", true, "avg"},
	"heart_rate": {"heart_rate", "心率", "bpm", false, "avg"},
	"spo2":       {"spo2", "血氧饱和度", "%", false, "avg"},
	"stress":     {"stress", "压力", "", false, "avg"},
	"sleep":      {"sleep", "睡眠", "", true, "sum"},
}

func metricLabel(k string) string {
	if d, ok := metricDefs[k]; ok {
		return d.Label
	}
	return k
}

// refCard 正常参考区间（来自公开的成人健康常识，不含任何问诊引导）。
func refCard(metric string) map[string]any {
	switch metric {
	case "heart_rate", "rest_hr":
		return map[string]any{
			"title": "心率参考区间",
			"items": []map[string]any{
				{"label": "静息心率", "range": "60 ~ 100 bpm"},
				{"label": "睡眠心率", "range": "40 ~ 60 bpm"},
				{"label": "运动峰值", "range": "约 220 − 年龄"},
			},
			"note": "长期静息心率偏低通常是心肺能力好的表现；持续高于 100 或伴随不适请就医。",
		}
	case "spo2":
		return map[string]any{
			"title": "血氧参考区间",
			"items": []map[string]any{
				{"label": "正常", "range": "95% ~ 100%"},
				{"label": "偏低", "range": "90% ~ 94%"},
				{"label": "需关注", "range": "< 90%"},
			},
			"note": "手环血氧为反射式测量，手腕姿势、佩戴松紧都会影响读数，单次偏低不必紧张。",
		}
	case "stress":
		return map[string]any{
			"title": "压力参考区间",
			"items": []map[string]any{
				{"label": "放松", "range": "0 ~ 29"},
				{"label": "正常", "range": "30 ~ 59"},
				{"label": "偏高", "range": "60 ~ 79"},
				{"label": "高压力", "range": "80 ~ 100"},
			},
			"note": "压力值由心率变异性推算，是趋势指标而不是诊断结论。",
		}
	case "steps":
		return map[string]any{
			"title": "步数参考",
			"items": []map[string]any{
				{"label": "久坐", "range": "< 5000 步"},
				{"label": "一般", "range": "5000 ~ 7500 步"},
				{"label": "达标", "range": "≥ 8000 步"},
			},
			"note": "比起总量，更值得关注的是每天的连续性——长时间完全不动比步数偏少影响更大。",
		}
	case "calories":
		return map[string]any{
			"title": "活动热量参考",
			"items": []map[string]any{
				{"label": "每日活动消耗", "range": "200 ~ 500 kcal"},
			},
			"note": "活动热量只统计走动、运动带来的消耗，不含基础代谢，所以和手表上的「总消耗」不是同一个数。",
		}
	case "sleep":
		return map[string]any{
			"title": "睡眠参考区间",
			"items": []map[string]any{
				{"label": "总时长", "range": "7 ~ 9 小时"},
				{"label": "深睡占比", "range": "15% ~ 25%"},
				{"label": "REM 占比", "range": "20% ~ 25%"},
			},
			"note": "分期比例比总时长更能反映睡眠结构；睡够但仍疲惫时优先看深睡和 REM 是否被压缩。",
		}
	}
	return map[string]any{}
}

type bucket struct {
	t  int64 // bucket 起点（毫秒）
	v  float64
	lo float64
	hi float64
	n  int64
}

func (b *bucket) add(v float64) {
	if b.n == 0 {
		b.lo, b.hi = v, v
	}
	if v < b.lo {
		b.lo = v
	}
	if v > b.hi {
		b.hi = v
	}
	b.v += v // 均值靠它，少了这行所有 avg 指标都会恒等于 0
	b.n++
}

func (b *bucket) avg() float64 {
	if b.n == 0 {
		return 0
	}
	return b.v / float64(b.n)
}

// fmtAt 极值标签上的时间戳。按粒度的自然单位取，年粒度写「2026」而不是
// 「2026-01」，周粒度的点是整天的桶，带 00:00 只是噪音。
func fmtAt(ms int64, grain string) string {
	t := time.UnixMilli(ms).In(tz8)
	switch grain {
	case "year":
		return t.Format("2006")
	case "month":
		return t.Format("2006-01")
	case "week":
		return t.Format("01-02")
	default:
		return t.Format("15:04")
	}
}

func fmtDay(ms int64) string { return time.UnixMilli(ms).In(tz8).Format("01-02") }

// fmtRangeEnd 详情页副标题的区间端点。原来的写法一律按「月-日」，
// 年粒度就变成「01-01 ~ 01-01」，看不出是 2020 到 2026。
func fmtRangeEnd(ms int64, grain string, span int64) string {
	t := time.UnixMilli(ms).In(tz8)
	switch grain {
	case "year":
		return t.Format("2006")
	case "month":
		return t.Format("2006-01")
	case "week":
		return t.Format("01-02")
	}
	// 日粒度有两种：单日高频采样给时刻，近 30 天趋势给月日
	if span > 2*dayMS {
		return t.Format("01-02")
	}
	return t.Format("15:04")
}

// MetricDetail 组装一个指标在指定粒度下的详情。
func (s *Store) MetricDetail(metric, date, grain, compare string) map[string]any {
	def, ok := metricDefs[metric]
	if !ok {
		return map[string]any{"ok": false, "err": "未知指标 " + metric}
	}
	switch grain {
	case "day", "week", "month", "year":
	default:
		grain = "day"
	}
	d := s.PickDate(date)
	if metric == "sleep" {
		return s.sleepDetail(d, grain, compare)
	}
	if def.Daily {
		return s.dailyMetricDetail(def, d, grain, compare)
	}
	return s.vitalMetricDetail(def, d, grain, compare)
}

// ---------------------------------------------------------------- 按天指标

func weekStart(d string) string {
	t, err := time.ParseInLocation("2006-01-02", d, tz8)
	if err != nil {
		return d
	}
	back := (int(t.Weekday()) + 6) % 7 // 周一为一周起点
	return t.AddDate(0, 0, -back).Format("2006-01-02")
}

// intradayDetail 步数 / 活动热量的「日」视图：00:00 ~ 24:00 的时段分布。
//
// 只有这两个指标有云端原始切片；其它日汇总指标（静息心率等）一天一个值，
// 画 48 根柱子纯属造数据。切到周/月/年仍走按天/按月的聚合，所以这里只接管 day。
func (s *Store) intradayDetail(def metricDef, d string, compare string) (map[string]any, bool) {
	items, ok := s.intradayItems(def.Key, d)
	if !ok {
		return nil, false
	}
	vals := make([]float64, 0, len(items))
	total, peak, peakAt, active := 0.0, -1.0, int64(0), 0
	for _, it := range items {
		v, _ := it["v"].(float64)
		vals = append(vals, v)
		total += v
		if v > 0 {
			active++
		}
		if v > peak {
			peak, peakAt = v, it["_t"].(int64)
		}
	}

	out := s.detailShell(def, d, "day", items, vals)
	start := dayStartMs(d)
	out["grain_unit"] = "天"
	out["intraday"] = true
	out["bucket_ms"] = sliceBucketMS
	out["from_ms"], out["to_ms"] = start, start+dayMS
	// 这里的 min/max 是「单个 30 分钟桶」的极值，不是日总量，统计口径单独给
	stats := map[string]any{"count": len(items), "buckets": 48, "active": active, "sum": round1(total)}
	if peak > 0 {
		stats["max"] = round1(peak)
		stats["peak_at"] = peakAt
	}
	out["stats"] = stats

	// 时段视图的极值只给「峰值时段」和「有活动的时段数」：
	// 48 根柱里必然有一串 0，按通用逻辑算出来的「最低 0 步」没有任何意义。
	pills := []map[string]any{}
	if peak > 0 {
		pills = append(pills, map[string]any{
			"kind": "max", "label": "峰值时段", "value": round1(peak), "unit": def.Unit,
			"at": peakAt, "text": fmtAt(peakAt, "day"),
		})
	}
	pills = append(pills, map[string]any{
		"kind": "count", "label": "有活动时段", "value": active, "unit": "个",
		"text": "30 分钟一档", "at": nil,
	})
	out["extrema"] = pills

	if ov := s.dayOverview(d, def.Key); ov != nil {
		if a, b := s.sliceSpan(d); a > 0 {
			ov["span"] = sliceSpanText(a, b)
		}
		out["day_overview"] = ov
	}
	out["sources"] = s.sourceDevices(d)
	out["related"] = s.dailyRelated(def.Key, d)
	if compare != "" {
		// 切片只能覆盖单日，叠加日汇总类指标会是一条平线；留给周/月/年视图
		out["compare_hint"] = "时段视图不提供叠加对比"
	}
	return out, true
}

func (s *Store) dailyMetricDetail(def metricDef, d, grain, compare string) map[string]any {
	if grain == "day" && (def.Key == "steps" || def.Key == "calories") {
		if out, ok := s.intradayDetail(def, d, compare); ok {
			return out
		}
	}
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	return s.dailyMetricDetailWithDB(db, def, d, grain, compare)
}

func (s *Store) dailyMetricDetailWithDB(db *sql.DB, def metricDef, d, grain, compare string) map[string]any {

	col := def.Key
	switch def.Key {
	case "calories":
		col = "COALESCE(NULLIF(active_calories,0), calories)"
	case "distance":
		// 库里存的是米，界面按公里读；换算放在 SQL 里，前端的取值口径统一
		col = "COALESCE(distance_m,0)/1000.0"
	case "floors":
		col = "COALESCE(floors,0)"
	}
	var from string
	switch grain {
	case "week":
		// 26 个自然周：从本周一往前 25 周的周一
		from = timeParseAdd(weekStart(d), -7*25)
	case "month":
		from = time.UnixMilli(dayStartMs(d) - int64(24*31)*dayMS).In(tz8).Format("2006-01-02")
	case "year":
		from = minValidDate
	default:
		from = time.UnixMilli(dayStartMs(d) - int64(29)*dayMS).In(tz8).Format("2006-01-02")
	}

	type row struct {
		date string
		v    float64
	}
	rows := []row{}
	if r, err := db.Query(fmt.Sprintf(`SELECT date, COALESCE(%s,0) FROM daily_summary
		WHERE date >= ? AND date <= ? ORDER BY date`, col), from, d); err == nil {
		for r.Next() {
			var ds string
			var v float64
			if r.Scan(&ds, &v) == nil {
				rows = append(rows, row{ds, v})
			}
		}
		r.Close()
	}

	bucketKey := func(ds string) (int64, string) {
		t := dayStartMs(ds)
		switch grain {
		case "week":
			return dayStartMs(weekStart(ds)), "wk"
		case "month":
			if len(ds) >= 8 {
				return dayStartMs(ds[:8] + "01"), "mo"
			}
			return t, "mo"
		case "year":
			if len(ds) >= 4 {
				return dayStartMs(ds[:4] + "-01-01"), "yr"
			}
			return t, "yr"
		default:
			return t, "d"
		}
	}

	agg := map[int64]*bucket{}
	order := []int64{}
	for _, r := range rows {
		k, _ := bucketKey(r.date)
		b, ok := agg[k]
		if !ok {
			b = &bucket{t: k}
			agg[k] = b
			order = append(order, k)
		}
		if def.Agg == "sum" {
			b.v += r.v
			b.n++
			b.lo, b.hi = b.v, b.v
		} else {
			b.add(r.v)
		}
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })

	items := []map[string]any{}
	vals := []float64{}
	for _, k := range order {
		b := agg[k]
		v := b.avg()
		if def.Agg == "sum" {
			v = b.v
		}
		v = round1(v)
		vals = append(vals, v)
		item := map[string]any{"_t": b.t, "v": v, "n": b.n}
		if grain != "day" || b.n > 1 {
			item["lo"], item["hi"] = v, v
		}
		// 周/月/年桶在悬停时要知道覆盖的日期范围
		items = append(items, item)
	}

	out := s.detailShell(def, d, grain, items, vals)
	out["grain_unit"] = map[string]string{"day": "天", "week": "周", "month": "月", "year": "年"}[grain]
	// 「日」视图本该是 24 小时分布，但历史日期没有原始切片，只能退回日汇总趋势。
	// 标出来，免得用户以为这是当天的时间轴。
	if grain == "day" {
		out["intraday_missing"] = true
	}

	if compare != "" {
		out["compare"] = s.compareSeriesWithDB(db, compare, d, grain, items, true)
	}
	// 关联卡片：同一份日汇总里就能凑齐，不再额外查库
	out["related"] = dailyRelatedWithDB(db, def.Key, d)
	return out
}

func timeParseAdd(d string, days int) string {
	t, err := time.ParseInLocation("2006-01-02", d, tz8)
	if err != nil {
		return d
	}
	return t.AddDate(0, 0, days).Format("2006-01-02")
}

// ---------------------------------------------------------------- 采样指标

func (s *Store) vitalMetricDetail(def metricDef, d, grain, compare string) map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}
	return s.vitalMetricDetailWithDB(db, def, d, grain, compare)
}

func (s *Store) vitalMetricDetailWithDB(db *sql.DB, def metricDef, d, grain, compare string) map[string]any {

	var start, end, bucketMS int64
	var byMonth bool
	day := dayStartMs(d)
	switch grain {
	case "week":
		start, end, bucketMS = day-int64(6)*dayMS, dayEndMs(d), int64(time.Hour/time.Millisecond)
	case "month":
		start, end, bucketMS = day-int64(29)*dayMS, dayEndMs(d), int64(3*time.Hour/time.Millisecond)
	case "year":
		byMonth = true
		start, end = dayStartMs(minValidDate), dayEndMs(d)
	default:
		start, end, bucketMS = day, dayEndMs(d), int64(5*time.Minute/time.Millisecond)
	}

	items := []map[string]any{}
	vals := []float64{}
	if byMonth {
		q := `SELECT substr(date,1,7) ym, AVG(value), MIN(value), MAX(value), COUNT(*)
			FROM vital_samples WHERE metric_type=? AND date>=? AND date<=?
			GROUP BY ym ORDER BY ym`
		if rows, err := db.Query(q, def.Key, minValidDate, d); err == nil {
			for rows.Next() {
				var ym string
				var avg, lo, hi float64
				var n int64
				if rows.Scan(&ym, &avg, &lo, &hi, &n) == nil {
					t, _ := time.ParseInLocation("2006-01", ym, tz8)
					items = append(items, map[string]any{
						"_t": t.UnixMilli(), "v": round1(avg), "lo": round1(lo), "hi": round1(hi), "n": n,
					})
					vals = append(vals, round1(avg))
				}
			}
			rows.Close()
		}
	} else {
		q := `SELECT (ts_ms/?)*? bt, AVG(value), MIN(value), MAX(value), COUNT(*)
			FROM vital_samples WHERE metric_type=? AND ts_ms BETWEEN ? AND ?
			GROUP BY bt ORDER BY bt`
		if rows, err := db.Query(q, bucketMS, bucketMS, def.Key, start, end); err == nil {
			for rows.Next() {
				var bt int64
				var avg, lo, hi float64
				var n int64
				if rows.Scan(&bt, &avg, &lo, &hi, &n) == nil {
					items = append(items, map[string]any{
						"_t": bt + bucketMS/2, "v": round1(avg), "lo": round1(lo), "hi": round1(hi), "n": n,
					})
					vals = append(vals, round1(avg))
				}
			}
			rows.Close()
		}
	}

	out := s.detailShell(def, d, grain, items, vals)
	out["from_ms"], out["to_ms"] = start, end
	out["bucket_ms"] = bucketMS

	if compare != "" {
		out["compare"] = s.compareSeriesWithDB(db, compare, d, grain, items, false)
	}
	out["related"] = vitalRelatedWithDB(db, def.Key, d, start, end)
	out["abnormal"] = abnormalCountWithDB(db, def.Key, start, end)

	// 原始明细：日/周/月粒度给最近 1200 条，年粒度太散不给
	if grain != "year" {
		list := []map[string]any{}
		if rows, err := db.Query(`SELECT ts_ms, value FROM vital_samples
			WHERE metric_type=? AND ts_ms BETWEEN ? AND ?
			ORDER BY ts_ms DESC LIMIT 1200`, def.Key, start, end); err == nil {
			for rows.Next() {
				var ts int64
				var v float64
				if rows.Scan(&ts, &v) == nil {
					list = append(list, map[string]any{"ts": ts, "v": round1(v)})
				}
			}
			rows.Close()
		}
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
		out["raw"] = map[string]any{"items": list, "count": len(list), "truncated": len(list) >= 1200}
	}
	return out
}

// ---------------------------------------------------------------- 公共外壳

func (s *Store) detailShell(def metricDef, d, grain string, items []map[string]any, vals []float64) map[string]any {
	stats := map[string]any{"count": len(vals)}
	if len(vals) > 0 {
		mn, mx, sum := vals[0], vals[0], 0.0
		for _, v := range vals {
			if v < mn {
				mn = v
			}
			if v > mx {
				mx = v
			}
			sum += v
		}
		stats["min"], stats["max"] = round1(mn), round1(mx)
		stats["avg"] = round1(sum / float64(len(vals)))
		if def.Agg == "sum" {
			stats["sum"] = round1(sum)
		}
	}
	from, to := "", ""
	if len(items) > 0 {
		a := items[0]["_t"].(int64)
		b := items[len(items)-1]["_t"].(int64)
		from, to = fmtRangeEnd(a, grain, b-a), fmtRangeEnd(b, grain, b-a)
	}
	out := map[string]any{
		"ok": true, "metric": def.Key, "label": def.Label, "unit": def.Unit,
		"grain": grain, "date": d, "daily": def.Daily,
		"items": items, "stats": stats, "range": map[string]string{"from": from, "to": to},
		"ref":     refCard(def.Key),
		"extrema": buildExtrema(def, items, grain),
	}
	return out
}

// buildExtrema 极值快捷标签：最高 / 最低各一条，点击后前端把横轴锁到该点附近。
func buildExtrema(def metricDef, items []map[string]any, grain string) []map[string]any {
	out := []map[string]any{}
	if len(items) == 0 {
		return out
	}
	hiItem, loItem := items[0], items[0]
	hiV, loV := math.Inf(-1), math.Inf(1)
	for _, it := range items {
		v, ok := it["v"].(float64)
		if !ok {
			continue
		}
		hi, okH := it["hi"].(float64)
		if !okH {
			hi = v
		}
		lo, okL := it["lo"].(float64)
		if !okL {
			lo = v
		}
		if hi > hiV {
			hiV, hiItem = hi, it
		}
		if lo < loV {
			loV, loItem = lo, it
		}
	}
	if !math.IsInf(hiV, 0) {
		out = append(out, map[string]any{
			"kind": "max", "label": "最高" + def.Label, "value": round1(hiV), "unit": def.Unit,
			"at": hiItem["_t"], "text": fmtAt(hiItem["_t"].(int64), grain),
		})
	}
	if !math.IsInf(loV, 0) && loV != hiV {
		out = append(out, map[string]any{
			"kind": "min", "label": "最低" + def.Label, "value": round1(loV), "unit": def.Unit,
			"at": loItem["_t"], "text": fmtAt(loItem["_t"].(int64), grain),
		})
	}
	return out
}

// abnormalCountWithDB 阈值超限次数（血氧 <95、心率 >100 / <50、压力 ≥80）。
func abnormalCountWithDB(db *sql.DB, metric string, start, end int64) map[string]any {
	q := ""
	label := ""
	limit := 0.0
	dir := "lt"
	switch metric {
	case "spo2":
		q, label, limit, dir = "spo2", "低于 95%", 95, "lt"
	case "heart_rate":
		q, label, limit, dir = "heart_rate", "高于 100 bpm", 100, "gt"
	case "stress":
		q, label, limit, dir = "stress", "高压力（≥80）", 80, "gte"
	case "rest_hr":
		q, label, limit, dir = "resting_heart_rate", "高于 100 bpm", 100, "gt"
	}
	if q == "" {
		return nil
	}
	op := "<"
	switch dir {
	case "gt":
		op = ">"
	case "gte":
		op = ">="
	}
	var n int64
	_ = db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM vital_samples
		WHERE metric_type=? AND ts_ms BETWEEN ? AND ? AND value %s ?`, op), q, start, end, limit).Scan(&n)
	if n == 0 {
		return nil
	}
	return map[string]any{"count": n, "label": label, "limit": limit}
}

// ---------------------------------------------------------------- 关联指标

func (s *Store) dailyRelated(metric, d string) []map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return nil
	}
	return dailyRelatedWithDB(db, metric, d)
}

func dailyRelatedWithDB(db *sql.DB, metric, d string) []map[string]any {

	var steps, restHR, avgHR, maxHR, minHR sql.NullInt64
	var cal, act, dist, sleepMin, deep, score sql.NullFloat64
	_ = db.QueryRow(`SELECT steps, calories, active_calories, distance_m, rest_hr, avg_hr,
		max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_score
		FROM daily_summary WHERE date=?`, d).Scan(&steps, &cal, &act, &dist, &restHR, &avgHR,
		&maxHR, &minHR, &sleepMin, &deep, &score)

	n := func(v sql.NullInt64) any {
		if !v.Valid {
			return "—"
		}
		return v.Int64
	}
	f := func(v sql.NullFloat64) any {
		if !v.Valid {
			return "—"
		}
		return round1(v.Float64)
	}

	switch metric {
	case "steps":
		return []map[string]any{
			{"label": "距离", "value": kmTxt(dist), "unit": distUnit(dist)},
			{"label": "活动热量", "value": f(act), "unit": "kcal"},
			{"label": "静息心率", "value": n(restHR), "unit": "bpm", "metric": "rest_hr"},
			{"label": "睡眠", "value": minTxt(sleepMin), "unit": "", "metric": "sleep"},
		}
	case "calories":
		return []map[string]any{
			{"label": "步数", "value": n(steps), "unit": "步", "metric": "steps"},
			{"label": "总热量", "value": f(cal), "unit": "kcal"},
			{"label": "距离", "value": kmTxt(dist), "unit": distUnit(dist)},
			{"label": "静息心率", "value": n(restHR), "unit": "bpm", "metric": "rest_hr"},
		}
	case "distance":
		return []map[string]any{
			{"label": "步数", "value": n(steps), "unit": "步", "metric": "steps"},
			{"label": "活动热量", "value": f(act), "unit": "kcal", "metric": "calories"},
			{"label": "静息心率", "value": n(restHR), "unit": "bpm", "metric": "rest_hr"},
			{"label": "睡眠", "value": minTxt(sleepMin), "unit": "", "metric": "sleep"},
		}
	case "floors":
		return []map[string]any{
			{"label": "步数", "value": n(steps), "unit": "步", "metric": "steps"},
			{"label": "距离", "value": kmTxt(dist), "unit": distUnit(dist), "metric": "distance"},
			{"label": "活动热量", "value": f(act), "unit": "kcal", "metric": "calories"},
			{"label": "静息心率", "value": n(restHR), "unit": "bpm", "metric": "rest_hr"},
		}
	case "rest_hr":
		return []map[string]any{
			{"label": "全天均值", "value": n(avgHR), "unit": "bpm", "metric": "heart_rate"},
			{"label": "最高心率", "value": n(maxHR), "unit": "bpm", "metric": "heart_rate"},
			{"label": "最低心率", "value": n(minHR), "unit": "bpm"},
			{"label": "睡眠", "value": minTxt(sleepMin), "unit": "", "metric": "sleep"},
		}
	}
	return nil
}

func vitalRelatedWithDB(db *sql.DB, metric, d string, start, end int64) []map[string]any {

	q := `SELECT COALESCE(ROUND(AVG(value),1),0), COALESCE(MIN(value),0), COALESCE(MAX(value),0), COUNT(*)
		FROM vital_samples WHERE metric_type=? AND ts_ms BETWEEN ? AND ?`
	var avg, lo, hi float64
	var cnt int64
	_ = db.QueryRow(q, metric, start, end).Scan(&avg, &lo, &hi, &cnt)

	var restHR, avgHR sql.NullInt64
	var steps sql.NullInt64
	_ = db.QueryRow(`SELECT rest_hr, avg_hr, steps FROM daily_summary WHERE date=?`, d).
		Scan(&restHR, &avgHR, &steps)

	// 睡眠期间的平均值：取当晚会话窗口内的采样
	var sAvg sql.NullFloat64
	_ = db.QueryRow(`SELECT AVG(v.value) FROM vital_samples v
		JOIN (SELECT MIN(session_start_ms) a, MAX(session_end_ms) b FROM sleep_stages WHERE date=?) s
		WHERE v.metric_type=? AND s.a IS NOT NULL AND v.ts_ms BETWEEN s.a AND s.b`,
		d, metric).Scan(&sAvg)

	nv := func(v sql.NullInt64) any {
		if !v.Valid {
			return "—"
		}
		return v.Int64
	}
	sv := func(v sql.NullFloat64) any {
		if !v.Valid || v.Float64 == 0 {
			return "—"
		}
		return round1(v.Float64)
	}

	switch metric {
	case "heart_rate":
		return []map[string]any{
			{"label": "区间", "value": fmt.Sprintf("%.0f ~ %.0f", lo, hi), "unit": "bpm"},
			{"label": "全天均值", "value": round1(avg), "unit": "bpm"},
			{"label": "静息心率", "value": nv(restHR), "unit": "bpm", "metric": "rest_hr"},
			{"label": "睡眠平均", "value": sv(sAvg), "unit": "bpm"},
		}
	case "spo2":
		return []map[string]any{
			{"label": "区间", "value": fmt.Sprintf("%.0f ~ %.0f", lo, hi), "unit": "%"},
			{"label": "平均血氧", "value": round1(avg), "unit": "%"},
			{"label": "睡眠平均", "value": sv(sAvg), "unit": "%"},
			{"label": "采样点", "value": cnt, "unit": "个"},
		}
	case "stress":
		return []map[string]any{
			{"label": "区间", "value": fmt.Sprintf("%.0f ~ %.0f", lo, hi), "unit": ""},
			{"label": "平均压力", "value": round1(avg), "unit": ""},
			{"label": "采样点", "value": cnt, "unit": "个"},
			{"label": "步数", "value": nv(steps), "unit": "步", "metric": "steps"},
		}
	}
	return nil
}

// kmTxt 返回数值，distUnit 给出配套单位：
// 不到 1 公里时按米显示，否则会冒出一个没有单位的 236。
func kmTxt(v sql.NullFloat64) any {
	if !v.Valid || v.Float64 == 0 {
		return "—"
	}
	if v.Float64 >= 1000 {
		return round2(v.Float64 / 1000)
	}
	return round1(v.Float64)
}

func distUnit(v sql.NullFloat64) string {
	if !v.Valid || v.Float64 == 0 || v.Float64 >= 1000 {
		return "km"
	}
	return "m"
}

func minTxt(v sql.NullFloat64) any {
	if !v.Valid || v.Float64 == 0 {
		return "—"
	}
	m := int(math.Round(v.Float64))
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// ---------------------------------------------------------------- 叠加对比

// compareSeries 取叠加对比指标的序列。
//
// 两条硬约束：
//  1. 必须落在主图的时间窗内。日汇总类指标的 week 粒度是「近 26 个自然周」，
//     直接拿来叠会在图上画出一条跨半年的线。
//  2. 主图是高密度采样（心率/血氧/压力）时，对比指标只有按天的数据，
//     得降到日粒度，否则按周/月 sum 出来是几万步的一条平线。
func (s *Store) compareSeriesWithDB(db *sql.DB, metric, d, grain string, mainItems []map[string]any, mainDaily bool) map[string]any {
	def, ok := metricDefs[metric]
	if !ok || metric == "sleep" {
		return nil
	}
	g := grain
	if !mainDaily && def.Daily {
		if grain == "year" {
			g = "month"
		} else {
			g = "day"
		}
	}
	var inner map[string]any
	if def.Daily {
		inner = s.dailyMetricDetailWithDB(db, def, d, g, "")
	} else {
		inner = s.vitalMetricDetailWithDB(db, def, d, g, "")
	}
	delete(inner, "related")
	delete(inner, "ref")
	delete(inner, "extrema")
	delete(inner, "raw")

	items, _ := inner["items"].([]map[string]any)
	items = clipToWindow(items, mainItems)
	return map[string]any{
		"metric": def.Key, "label": def.Label, "unit": def.Unit,
		"items": items, "daily": def.Daily,
	}
}

// clipToWindow 按主图首尾时间戳裁剪对比序列，容忍半个桶的边界误差。
func clipToWindow(items, main []map[string]any) []map[string]any {
	if len(items) == 0 || len(main) == 0 {
		return items
	}
	lo, hi := int64(0), int64(0)
	for _, it := range main {
		if t, ok := it["_t"].(int64); ok {
			if lo == 0 || t < lo {
				lo = t
			}
			if t > hi {
				hi = t
			}
		}
	}
	if lo == 0 || hi == 0 {
		return items
	}
	// 主图是首尾相接的桶，右边界放宽一天，避免最后一个点被判出界
	pad := int64(36 * 3600 * 1000)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		t, ok := it["_t"].(int64)
		if !ok || t < lo-pad || t > hi+pad {
			continue
		}
		out = append(out, it)
	}
	return out
}

// ---------------------------------------------------------------- 睡眠

func (s *Store) sleepDetail(d, grain, compare string) map[string]any {
	db, release := s.lease()
	defer release()
	if db == nil {
		return map[string]any{"ok": false, "err": "数据库已关闭"}
	}

	if grain == "day" {
		night := sleepNightWithDB(db, d)
		items := []map[string]any{}
		stages := []map[string]any{}
		if night != nil {
			if raw, ok := night["items"].([]map[string]any); ok {
				for _, it := range raw {
					start, _ := it["start_time"].(int64)
					end, _ := it["end_time"].(int64)
					state, _ := it["state"].(int)
					if start == 0 || end <= start {
						continue
					}
					stages = append(stages, map[string]any{
						"start": start * 1000, "end": end * 1000, "stage": it["stage"],
						"min": it["min"], "state": state,
					})
					// 阶梯图：段起点与段终点各一个点
					items = append(items, map[string]any{"_t": start * 1000, "v": float64(state), "lo": float64(state), "hi": float64(state), "n": 1})
					items = append(items, map[string]any{"_t": end * 1000, "v": float64(state), "lo": float64(state), "hi": float64(state), "n": 1})
				}
			}
		}
		out := map[string]any{
			"ok": true, "metric": "sleep", "label": "睡眠", "unit": "min",
			"grain": "day", "date": d, "daily": true,
			"items": items, "stages": stages, "night": night,
			"stats": map[string]any{},
			"range": map[string]string{"from": d, "to": d},
			"ref":   refCard("sleep"),
		}
		if night != nil {
			out["stats"] = map[string]any{
				"total": night["sleep_total_duration"], "deep": night["sleep_deep_duration"],
				"light": night["sleep_light_duration"], "rem": night["sleep_rem_duration"],
				"awake": night["sleep_awake_duration"], "score": night["sleep_score"],
			}
		}
		if compare == "heart_rate" || compare == "spo2" {
			out["compare"] = sleepOverlayWithDB(db, compare, d)
		}
		out["related"] = sleepRelatedWithDB(db, d, night)
		return out
	}

	// 周/月/年：每晚一根柱，附四期时长
	var limit int
	switch grain {
	case "week":
		limit = 7
	case "month":
		limit = 30
	default:
		limit = 400
	}
	dates := []string{}
	if rows, err := db.Query(`SELECT DISTINCT date FROM sleep_stages WHERE date>=? AND date<=?
		ORDER BY date DESC LIMIT ?`, minValidDate, d, limit); err == nil {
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

	items := []map[string]any{}
	vals := []float64{}
	for _, ds := range dates {
		n := sleepNightWithDB(db, ds)
		if n == nil {
			continue
		}
		total, _ := n["sleep_total_duration"].(float64)
		vals = append(vals, total)
		items = append(items, map[string]any{
			"_t": dayStartMs(ds), "v": total, "n": 1,
			"date": ds, "score": n["sleep_score"],
			"parts": map[string]any{
				"deep": n["sleep_deep_duration"], "light": n["sleep_light_duration"],
				"rem": n["sleep_rem_duration"], "awake": n["sleep_awake_duration"],
			},
		})
	}
	out := map[string]any{
		"ok": true, "metric": "sleep", "label": "睡眠", "unit": "min",
		"grain": grain, "date": d, "daily": true,
		"items": items, "stats": map[string]any{"count": len(items)},
		"range": map[string]string{"from": d, "to": d},
		"ref":   refCard("sleep"), "related": sleepRelatedWithDB(db, d, nil),
	}
	if len(dates) > 0 {
		out["range"] = map[string]string{"from": dates[0], "to": dates[len(dates)-1]}
	}
	if len(vals) > 0 {
		sum := 0.0
		mn, mx := vals[0], vals[0]
		for _, v := range vals {
			sum += v
			if v < mn {
				mn = v
			}
			if v > mx {
				mx = v
			}
		}
		out["stats"] = map[string]any{"count": len(vals), "avg": round1(sum / float64(len(vals))),
			"min": round1(mn), "max": round1(mx), "sum": round1(sum)}
	}
	return out
}

// sleepOverlayWithDB 睡眠详情叠加夜间心率 / 血氧：窗口取当晚会话边界。
func sleepOverlayWithDB(db *sql.DB, metric, d string) map[string]any {
	var a, b int64
	_ = db.QueryRow(`SELECT COALESCE(MIN(session_start_ms),0), COALESCE(MAX(session_end_ms),0)
		FROM sleep_stages WHERE date=?`, d).Scan(&a, &b)
	if a == 0 || b <= a {
		return nil
	}
	def := metricDefs[metric]
	items := []map[string]any{}
	bucket := int64(15 * 60 * 1000)
	q := `SELECT (ts_ms/?)*? bt, AVG(value), MIN(value), MAX(value), COUNT(*)
		FROM vital_samples WHERE metric_type=? AND ts_ms BETWEEN ? AND ? GROUP BY bt ORDER BY bt`
	if rows, err := db.Query(q, bucket, bucket, def.Key, a, b); err == nil {
		for rows.Next() {
			var bt int64
			var avg, lo, hi float64
			var n int64
			if rows.Scan(&bt, &avg, &lo, &hi, &n) == nil {
				items = append(items, map[string]any{"_t": bt + bucket/2, "v": round1(avg), "lo": round1(lo), "hi": round1(hi), "n": n})
			}
		}
		rows.Close()
	}
	return map[string]any{"metric": def.Key, "label": def.Label, "unit": def.Unit, "items": items, "daily": false,
		"from_ms": a, "to_ms": b}
}

func sleepRelatedWithDB(db *sql.DB, d string, night map[string]any) []map[string]any {
	var restHR, avgHR sql.NullInt64
	_ = db.QueryRow(`SELECT rest_hr, avg_hr FROM daily_summary WHERE date=?`, d).Scan(&restHR, &avgHR)
	nv := func(v sql.NullInt64) any {
		if !v.Valid {
			return "—"
		}
		return v.Int64
	}
	var sHR sql.NullFloat64
	_ = db.QueryRow(`SELECT AVG(v.value) FROM vital_samples v
		JOIN (SELECT MIN(session_start_ms) a, MAX(session_end_ms) b FROM sleep_stages WHERE date=?) s
		WHERE v.metric_type='heart_rate' AND s.a IS NOT NULL AND v.ts_ms BETWEEN s.a AND s.b`, d).Scan(&sHR)
	sh := any("—")
	if sHR.Valid && sHR.Float64 > 0 {
		sh = round1(sHR.Float64)
	}
	return []map[string]any{
		{"label": "睡眠心率", "value": sh, "unit": "bpm", "metric": "heart_rate"},
		{"label": "静息心率", "value": nv(restHR), "unit": "bpm", "metric": "rest_hr"},
		{"label": "全天均值", "value": nv(avgHR), "unit": "bpm", "metric": "heart_rate"},
		{"label": "步数", "value": stepsOfWithDB(db, d), "unit": "步", "metric": "steps"},
	}
}

func stepsOfWithDB(db *sql.DB, d string) any {
	var v sql.NullInt64
	_ = db.QueryRow(`SELECT steps FROM daily_summary WHERE date=?`, d).Scan(&v)
	if !v.Valid {
		return "—"
	}
	return v.Int64
}
