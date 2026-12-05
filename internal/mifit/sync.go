package mifit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// DataSource 一类可拉取的数据域。
type DataSource struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	File  string `json:"file"`
}

// HealthSources 依次拉取的健康数据域（key 为云端 get_fitness_data_by_time 的 key）。
var HealthSources = []DataSource{
	{Key: "steps", Label: "步数与距离", File: "daily_activity"},
	{Key: "calories", Label: "活动热量", File: "daily_activity"},
	{Key: "heart_rate", Label: "全天心率", File: "heart_rate"},
	{Key: "resting_heart_rate", Label: "静息心率", File: "resting_heart_rate"},
	{Key: "sleep", Label: "睡眠", File: "sleep"},
	{Key: "spo2", Label: "血氧", File: "spo2"},
	{Key: "stress", Label: "压力", File: "stress"},
	{Key: "weight", Label: "体重与身体成分", File: "body_measurements"},
	{Key: "abnormal_heart_beat", Label: "异常心搏", File: "abnormal_heart_beat"},
}

// ---------------- 通用取值工具 ----------------

type vmap map[string]any

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		var f float64
		if _, err := fmt.Sscanf(t, "%g", &f); err == nil {
			return f, true
		}
	}
	return 0, false
}

func (m vmap) num(keys ...string) (float64, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if f, ok2 := toFloat(v); ok2 {
				return f, true
			}
		}
	}
	return 0, false
}

func (m vmap) int0(keys ...string) int {
	if f, ok := m.num(keys...); ok {
		return int(f)
	}
	return 0
}

func (m vmap) str(keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok2 := v.(string); ok2 && s != "" {
				return s
			}
		}
	}
	return ""
}

func (m vmap) items(key string) []vmap {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]vmap, 0, len(list))
	for _, it := range list {
		if mm, ok := it.(map[string]any); ok {
			out = append(out, vmap(mm))
		}
	}
	return out
}

// secOf 把任意时间戳统一成「秒」。
// 小米云端不同接口混用两种单位：多数是 10 位秒级，个别字段（如 date_time）给
// 13 位毫秒级。统一按 < 1e11 视为秒处理，否则除以 1000，避免后面按小时差算成
// 1970 年或公元 5 万年。
func secOf(ts int64) int64 {
	if ts >= millisecondFloor {
		return ts / 1000
	}
	return ts
}

// millisecondFloor 12 位整数分界：小于它一定是秒级。
const millisecondFloor = 100_000_000_000

func recordTime(item vmap) (int64, int) {
	ts := secOf(int64(item.int0("time", "timestamp", "start_time")))
	offset := item.int0("zone_offset")
	return ts, offset
}

func fmtTS(ts int64, offset int) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(secOf(ts), 0).In(time.FixedZone("", offset)).Format("2006-01-02T15:04:05-07:00")
}

func dateTS(ts int64, offset int) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(secOf(ts), 0).In(time.FixedZone("", offset)).Format("2006-01-02")
}

func parseValue(item vmap) vmap {
	raw, ok := item["value"]
	if !ok {
		return vmap{}
	}
	switch t := raw.(type) {
	case map[string]any:
		return vmap(t)
	case string:
		out := map[string]any{}
		if err := json.Unmarshal([]byte(t), &out); err == nil {
			return vmap(out)
		}
	}
	return vmap{}
}

// ---------------- 云端拉取 ----------------

// SliceDays 单个请求覆盖的最大天数。
// 小米云端单数据域最多翻 200 页，心率一天约 1400 条，跨度过大就会在
// 第 200 页被静默截断（而且截掉的是最新的那一段）。按 15 天切片请求，
// 单片的记录量远低于上限。
const SliceDays = 15

// maxPages 单片翻页上限，与云端约定一致。
const maxPages = 200

type fitnessReq struct {
	StartTime int64  `json:"start_time"`
	EndTime   int64  `json:"end_time"`
	Key       string `json:"key"`
	NextKey   string `json:"next_key,omitempty"`
}

type sportsReq struct {
	StartTime int64  `json:"start_time"`
	EndTime   int64  `json:"end_time"`
	Limit     int    `json:"limit"`
	NextKey   string `json:"next_key,omitempty"`
}

type fitnessResp struct {
	DataList []map[string]any `json:"data_list"`
	HasMore  bool             `json:"has_more"`
	NextKey  string           `json:"next_key"`
}

type sportsResp struct {
	SportRecords []map[string]any `json:"sport_records"`
	HasMore      bool             `json:"has_more"`
	NextKey      string           `json:"next_key"`
}

// FetchResult 一次拉取的统计，用来区分「拉全了」和「撞上翻页上限」。
type FetchResult struct {
	Items     []vmap `json:"items"`
	Pages     int    `json:"pages"`
	Truncated bool   `json:"truncated"`
	Slices    int    `json:"slices"`
}

// PageFunc 每翻一页回调一次，用于把真实翻页进度打到折叠日志里。
type PageFunc func(slice, page, gotTotal int)

// FetchFitnessKey 拉取指定 key 在时间窗口内的全部记录（单一窗口，自动翻页）。
// 保留给自检和小窗口探测用；正式同步走 FetchFitnessSliced。
func (s *Session) FetchFitnessKey(key string, start, end int64, onPage func(page, got int)) ([]vmap, error) {
	res, err := s.fetchFitnessWindow(key, start, end, onPage)
	return res.Items, err
}

// FetchFitnessSliced 把窗口切成 SliceDays 天一片，逐片拉取后合并，
// 从根上避开单次请求的 200 页上限；任一片撞上限都会置 Truncated。
func (s *Session) FetchFitnessSliced(key string, start, end int64, onPage PageFunc) (FetchResult, error) {
	var out FetchResult
	if start <= 0 || end <= 0 || end < start {
		return out, fmt.Errorf("%s 时间窗口非法: %d ~ %d", key, start, end)
	}
	sliceSec := int64(SliceDays * 86400)
	var all []vmap
	for cs := start; cs <= end; cs += sliceSec {
		ce := cs + sliceSec - 1
		if ce > end {
			ce = end
		}
		out.Slices++
		pageHook := func(page, got int) {
			if onPage != nil {
				onPage(out.Slices, page, len(all)+got)
			}
		}
		res, err := s.fetchFitnessWindow(key, cs, ce, pageHook)
		if err != nil {
			return out, err
		}
		out.Pages += res.Pages
		if res.Truncated {
			out.Truncated = true
		}
		all = append(all, res.Items...)
	}
	out.Items = all
	return out, nil
}

// fetchFitnessWindow 单一时间窗口的翻页实现。
func (s *Session) fetchFitnessWindow(key string, start, end int64, onPage func(page, got int)) (FetchResult, error) {
	var (
		res     FetchResult
		all     []vmap
		nextKey string
		seen    = map[string]bool{}
	)
	for page := 1; page <= maxPages; page++ {
		res.Pages = page
		raw, err := s.Post(apiFitnessBy, fitnessReq{StartTime: start, EndTime: end, Key: key, NextKey: nextKey}, nil)
		if err != nil {
			return res, err
		}
		var r fitnessResp
		if err := json.Unmarshal(raw, &r); err != nil {
			return res, fmt.Errorf("解析 %s 响应失败: %w", key, err)
		}
		for _, it := range r.DataList {
			all = append(all, vmap(it))
		}
		if onPage != nil {
			onPage(page, len(all))
		}
		if !r.HasMore || r.NextKey == "" || seen[r.NextKey] {
			res.Truncated = false
			res.Items = all
			return res, nil
		}
		seen[r.NextKey] = true
		nextKey = r.NextKey
		if page == maxPages {
			// 翻到上限还有下一页：这一片没拉完，必须显式标记，不能当成功。
			res.Truncated = true
		}
	}
	res.Items = all
	return res, nil
}

// FetchSportRecords 拉取运动记录汇总。
func (s *Session) FetchSportRecords(start, end int64, onPage func(page, got int)) ([]vmap, error) {
	var (
		all     []vmap
		nextKey string
		seen    = map[string]bool{}
	)
	for page := 1; page <= maxPages; page++ {
		raw, err := s.Post(apiSportBy, sportsReq{StartTime: start, EndTime: end, Limit: 50, NextKey: nextKey}, nil)
		if err != nil {
			return all, err
		}
		var r sportsResp
		if err := json.Unmarshal(raw, &r); err != nil {
			return all, fmt.Errorf("解析运动记录响应失败: %w", err)
		}
		for _, it := range r.SportRecords {
			all = append(all, vmap(it))
		}
		if onPage != nil {
			onPage(page, len(all))
		}
		if !r.HasMore || r.NextKey == "" || seen[r.NextKey] {
			break
		}
		seen[r.NextKey] = true
		nextKey = r.NextKey
	}
	return all, nil
}

// ---------------- 清洗 / 归一化 ----------------

type dailyRow struct {
	Date       string   `json:"date"`
	Steps      int      `json:"steps"`
	DistanceM  float64  `json:"distance_m"`
	ActiveKcal float64  `json:"active_kcal"`
	TimeZone   string   `json:"timezone"`
	LastSync   string   `json:"last_record_at"`
	SIDs       []string `json:"source_sids"`
}

// stepBucketSec 步数/热量的合并时间桶。
// 小米官方日汇总就是按 30 分钟桶「跨设备取最大」再相加：用同一规则重算
// 11-06/11-07 两天，与官方值 2098 / 2289 分毫不差，而直接两条 sid 相加会
// 得到 3652 / 4330。手机和手环记的是同一段路，不能相加。
const stepBucketSec = 1800

// bucketMax 把切片按时间桶归并，每个桶取跨设备的最大值累加。
func bucketMax(items []vmap, field string, dayOf func(int64, int) string) (map[string]float64, map[string]map[string]bool, map[string]string) {
	type key struct {
		day    string
		bucket int64
	}
	acc := map[key]map[string]float64{} // bucket -> sid -> value
	total := map[string]float64{}
	sids := map[string]map[string]bool{}
	last := map[string]string{}
	maxTS := map[string]int64{}
	for _, item := range items {
		ts, off := recordTime(item)
		if ts == 0 {
			continue
		}
		p := parseValue(item)
		f, ok := p.num(field)
		if !ok {
			continue
		}
		day := dayOf(ts, off)
		sid := item.str("sid")
		if sid == "" {
			sid = "default"
		}
		k := key{day, (ts / stepBucketSec) * stepBucketSec}
		if acc[k] == nil {
			acc[k] = map[string]float64{}
		}
		acc[k][sid] += f
		if sids[day] == nil {
			sids[day] = map[string]bool{}
		}
		sids[day][sid] = true
		if last[day] == "" || ts > maxTS[day] {
			last[day] = fmtTS(ts, off)
			maxTS[day] = ts
		}
	}
	for k, perSID := range acc {
		max := 0.0
		for _, v := range perSID {
			if v > max {
				max = v
			}
		}
		total[k.day] += max
	}
	return total, sids, last
}

// NormalizeDaily 把 steps / calories 两类原始记录合并成按日汇总。
// 多设备（手机 + 手环）不求和：同一 30 分钟桶内取最大值，再按桶累加，
// 与小米官方日汇总口径一致。
func NormalizeDaily(steps, calories []vmap) []dailyRow {
	stepTotals, sids, lastSync := bucketMax(steps, "steps", dateTS)
	distTotals, _, _ := bucketMax(steps, "distance", dateTS)
	calTotals, calSIDs, calLast := bucketMax(calories, "calories", dateTS)

	rows := map[string]*dailyRow{}
	get := func(date string) *dailyRow {
		if r, ok := rows[date]; ok {
			return r
		}
		r := &dailyRow{Date: date, TimeZone: "UTC"}
		rows[date] = r
		return r
	}
	for date, v := range stepTotals {
		r := get(date)
		r.Steps = int(v + 0.5)
		r.DistanceM = distTotals[date]
		r.TimeZone = "Asia/Shanghai"
		r.LastSync = lastSync[date]
	}
	for date, v := range calTotals {
		r := get(date)
		r.ActiveKcal = v
		if r.LastSync == "" {
			r.LastSync = calLast[date]
		}
	}
	for date, set := range sids {
		r := get(date)
		for sid := range set {
			r.SIDs = append(r.SIDs, sid)
		}
		sort.Strings(r.SIDs)
	}
	for date, set := range calSIDs {
		r := get(date)
		have := map[string]bool{}
		for _, s := range r.SIDs {
			have[s] = true
		}
		for sid := range set {
			if !have[sid] {
				r.SIDs = append(r.SIDs, sid)
			}
		}
		sort.Strings(r.SIDs)
	}

	out := make([]dailyRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

type sleepSeg struct {
	StartTS int64  `json:"start_ts"`
	EndTS   int64  `json:"end_ts"`
	Stage   string `json:"stage"`
}

type sleepRow struct {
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
	TimeZone    string         `json:"timezone"`
}

// 分期状态码与小米字段的对应关系是拿真实 payload 交叉验证出来的：
//
//	state=2 的分钟数与 sleep_deep_duration 完全相等，3 对 sleep_light_duration，
//	5 对 sleep_awake_duration，4 是剩下的 REM。
//
// 旧映射（1=deep,2=light,3=light,4=awake,5=rem）把深睡并进浅睡、REM 记成清醒，
// 落库后 deep 恒为 0、awake 虚高，这里必须按官方编码改回来。
// state=6 是「整段容器」，不含真实分期，单独走 Container 标记。
var sleepStageName = map[int]string{2: "deep", 3: "light", 4: "rem", 5: "awake"}

const sleepContainerState = 6

// NormalizeSleep 归一化睡眠记录（含分期时长与逐段明细）。
// 午睡（is_nap）与「整段容器」记录在这里就标记出来，交给 PickBestSleep 决定去留。
func NormalizeSleep(records []vmap) []sleepRow {
	out := make([]sleepRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		ts, off := recordTime(item)
		startTS := secOf(int64(p.int0("bedtime", "device_bedtime", "bed_timestamp")))
		endTS := secOf(int64(p.int0("wake_up_time", "device_wake_up_time", "out_bed_timestamp")))
		if endTS == 0 {
			endTS = ts
		}
		if startTS == 0 || endTS == 0 {
			continue
		}
		durationMin := p.int0("duration")
		if durationMin == 0 {
			durationMin = int((endTS - startTS) / 60)
		}
		awakeMin := p.int0("awake_duration", "sleep_awake_duration")
		asleepMin := durationMin - awakeMin
		if asleepMin < 0 {
			asleepMin = 0
		}
		stages := map[string]int{"deep": 0, "light": 0, "rem": 0, "awake": 0}
		segs := make([]sleepSeg, 0, 8)
		stagedMin := 0
		containerOnly := true
		states := p.items("items")
		for _, seg := range states {
			segStart := secOf(int64(seg.int0("start_time")))
			segEnd := secOf(int64(seg.int0("end_time")))
			mins := int((segEnd - segStart) / 60)
			if mins <= 0 {
				continue
			}
			code := seg.int0("state")
			if code != sleepContainerState {
				containerOnly = false
			}
			name, ok := sleepStageName[code]
			if !ok {
				continue // state=6 容器段与未知码一概不计入分期
			}
			stages[name] += mins
			stagedMin += mins
			segs = append(segs, sleepSeg{StartTS: segStart, EndTS: segEnd, Stage: name})
		}
		out = append(out, sleepRow{
			Date:        dateTS(endTS, off),
			Start:       fmtTS(startTS, off),
			End:         fmtTS(endTS, off),
			StartTS:     startTS,
			EndTS:       endTS,
			DurationMin: durationMin,
			AsleepMin:   asleepMin,
			AwakeMin:    awakeMin,
			Stages:      stages,
			Segments:    segs,
			StagedMin:   stagedMin,
			Score:       p.int0("score", "sleep_score"),
			IsNap:       p.int0("is_nap") == 1,
			Container:   len(states) > 0 && containerOnly,
			SID:         item.str("sid"),
			TimeZone:    item.str("zone_name"),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EndTS < out[j].EndTS })
	return out
}

// PickBestSleep 每个「醒来日」只留一条会话。
// 同一晚手机和手环各报一条：手机有 2/3/4/5 精细分期，手环只有 state=6 整段。
// 旧实现按结束时间顺序覆盖 daily_summary，谁后醒谁赢，于是深睡/评分经常被
// 手环那条清零。现在按「有效分期时长最长」挑，精细分期永远优先；
// 只有某晚压根没有分期记录时，才退化成一条 unclassified 整段块，保证时间轴不空。
func PickBestSleep(rows []sleepRow) []sleepRow {
	byDate := map[string]sleepRow{}
	order := []string{}
	for _, r := range rows {
		if r.IsNap || badSleep(r) {
			continue
		}
		cur, ok := byDate[r.Date]
		if !ok {
			byDate[r.Date] = r
			order = append(order, r.Date)
			continue
		}
		if better(r, cur) {
			byDate[r.Date] = r
		}
	}
	// 没有任何分期记录的日期，用容器记录补一块 unclassified
	for _, r := range rows {
		if r.IsNap || badSleep(r) {
			continue
		}
		if cur, ok := byDate[r.Date]; ok && cur.StagedMin > 0 {
			continue
		}
		if _, ok := byDate[r.Date]; !ok {
			byDate[r.Date] = r
			order = append(order, r.Date)
		}
	}
	out := make([]sleepRow, 0, len(order))
	for _, d := range order {
		out = append(out, byDate[d])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

func badSleep(r sleepRow) bool {
	return r.Date == "" || r.StartTS <= 0 || r.EndTS <= r.StartTS
}

func better(a, b sleepRow) bool {
	if a.StagedMin != b.StagedMin {
		return a.StagedMin > b.StagedMin
	}
	return a.EndTS > b.EndTS
}

type hrRow struct {
	TS       int64  `json:"ts"`
	Time     string `json:"time"`
	BPM      int    `json:"bpm"`
	Type     string `json:"type"`
	TimeZone string `json:"timezone"`
}

// NormalizeHeartRate 归一化心率采样。
func NormalizeHeartRate(records []vmap, kind string) []hrRow {
	out := make([]hrRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		ts, off := recordTime(item)
		if kind == "resting" {
			if v := secOf(int64(p.int0("date_time"))); v > 0 {
				ts = v
			}
		}
		bpm := p.int0("bpm", "heart_rate", "value")
		if ts == 0 || bpm == 0 {
			continue
		}
		typ := kind
		if kind == "all" {
			typ = "passive"
			if p.int0("type") != 0 {
				typ = "active"
			}
		}
		out = append(out, hrRow{TS: ts, Time: fmtTS(ts, off), BPM: bpm, Type: typ, TimeZone: item.str("zone_name")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

type spo2Row struct {
	TS   int64  `json:"ts"`
	Time string `json:"time"`
	SpO2 int    `json:"spo2"`
}

func NormalizeSpo2(records []vmap) []spo2Row {
	out := make([]spo2Row, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		ts, off := recordTime(item)
		if v := secOf(int64(p.int0("time"))); v > 0 {
			ts = v
		}
		v := p.int0("spo2", "value")
		if ts == 0 || v == 0 {
			continue
		}
		out = append(out, spo2Row{TS: ts, Time: fmtTS(ts, off), SpO2: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

type stressRow struct {
	TS    int64  `json:"ts"`
	Time  string `json:"time"`
	Score int    `json:"stress"`
	Level string `json:"level"`
}

func NormalizeStress(records []vmap) []stressRow {
	out := make([]stressRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		ts, off := recordTime(item)
		if v := secOf(int64(p.int0("time"))); v > 0 {
			ts = v
		}
		score := p.int0("stress", "score", "value")
		if ts == 0 || score == 0 {
			continue
		}
		level := "low"
		if score >= 60 {
			level = "high"
		} else if score >= 30 {
			level = "medium"
		}
		out = append(out, stressRow{TS: ts, Time: fmtTS(ts, off), Score: score, Level: level})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

type bodyRow struct {
	TS          int64   `json:"ts"`
	Time        string  `json:"time"`
	WeightKg    float64 `json:"weight_kg"`
	BMI         float64 `json:"bmi"`
	BodyFatPct  float64 `json:"body_fat_pct"`
	MusclePct   float64 `json:"muscle_rate"`
	WaterPct    float64 `json:"moisture_rate"`
	BoneMassKg  float64 `json:"bone_mass_kg"`
	VisceralFat int     `json:"visceral_fat"`
	BMRKcal     int     `json:"basal_metabolism_kcal"`
	BodyAge     int     `json:"body_age"`
}

func NormalizeBody(records []vmap) []bodyRow {
	out := make([]bodyRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		ts, off := recordTime(item)
		w, ok := p.num("weight")
		if ts == 0 || !ok {
			continue
		}
		row := bodyRow{TS: ts, Time: fmtTS(ts, off), WeightKg: w,
			VisceralFat: p.int0("visceral_fat"), BMRKcal: p.int0("basal_metabolism"), BodyAge: p.int0("body_age")}
		if f, ok := p.num("bmi"); ok {
			row.BMI = f
		}
		if f, ok := p.num("body_fat_rate"); ok {
			row.BodyFatPct = f
		}
		if f, ok := p.num("muscle_rate"); ok {
			row.MusclePct = f
		}
		if f, ok := p.num("moisture_rate"); ok {
			row.WaterPct = f
		}
		if f, ok := p.num("bone_mass"); ok {
			row.BoneMassKg = f
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

type workoutRow struct {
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

func NormalizeWorkouts(records []vmap) []workoutRow {
	out := make([]workoutRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		off := item.int0("zone_offset")
		startTS := secOf(int64(p.int0("start_time")))
		if startTS == 0 {
			startTS, _ = recordTime(item)
		}
		endTS := secOf(int64(p.int0("end_time")))
		duration := p.int0("duration")
		if endTS == 0 && startTS > 0 {
			endTS = startTS + int64(duration)
		}
		if startTS == 0 || endTS == 0 {
			continue
		}
		durMin := duration / 60
		if durMin == 0 {
			durMin = int((endTS - startTS) / 60)
		}
		row := workoutRow{
			TS: startTS, Start: fmtTS(startTS, off), End: fmtTS(endTS, off),
			DurationMin: durMin,
			AvgHR:       p.int0("avg_hrm"), MaxHR: p.int0("max_hrm"),
			Steps: p.int0("steps", "total_steps"),
		}
		row.Type = item.str("category", "key")
		if row.Type == "" {
			row.Type = p.str("sport_type")
		}
		if row.Type == "" {
			row.Type = "workout"
		}
		if f, ok := p.num("distance"); ok {
			row.DistanceM = f
		}
		if f, ok := p.num("calories", "total_cal"); ok {
			row.Calories = f
		}
		if f, ok := p.num("avg_pace"); ok {
			row.AvgPace = f
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

type eventRow struct {
	StartTS     int64  `json:"start_ts"`
	EndTS       int64  `json:"end_ts"`
	Start       string `json:"start"`
	End         string `json:"end"`
	DurationSec int64  `json:"duration_sec"`
}

func NormalizeAbnormalHR(records []vmap) []eventRow {
	out := make([]eventRow, 0, len(records))
	for _, item := range records {
		p := parseValue(item)
		off := item.int0("zone_offset")
		startTS := secOf(int64(p.int0("start_time")))
		if startTS == 0 {
			startTS, _ = recordTime(item)
		}
		endTS := secOf(int64(p.int0("end_time")))
		if endTS == 0 {
			endTS = startTS
		}
		if startTS == 0 {
			continue
		}
		out = append(out, eventRow{StartTS: startTS, EndTS: endTS, Start: fmtTS(startTS, off),
			End: fmtTS(endTS, off), DurationSec: endTS - startTS})
	}
	return out
}

// ---------------- 落盘 ----------------

type FileInfo struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Count int    `json:"count"`
}

type datasetFile struct {
	Type        string `json:"type"`
	GeneratedAt string `json:"generated_at"`
	Count       int    `json:"count"`
	Records     any    `json:"records"`
}

func writeJSON(dir, name string, v any) (int64, error) {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return 0, err
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return 0, err
	}
	return int64(len(buf)), nil
}

func writeDataset(dir, fileName, typ string, records any, count int) (FileInfo, error) {
	payload := datasetFile{Type: typ, GeneratedAt: time.Now().Format(time.RFC3339), Count: count, Records: records}
	size, err := writeJSON(dir, fileName, payload)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{Name: fileName, Bytes: size, Count: count}, nil
}
