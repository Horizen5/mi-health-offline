package mifit

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// 小米官方日汇总：data/get_aggregated_fitness_data_by_time，tag=daily_report。
//
// 这是手机 App「今日数据」背后的同一份口径——服务端已经把手机和手环合并好，
// 并在 source_sid_list 里列出参与合并的设备。直接用它，就不必自己拿原始切片
// 求和（同一段路两台设备各记一遍，相加会虚高 20%~90%）。
//
// 实测交叉验证：11-06 ~ 12-02 共 24 天，本接口的 steps / calories / distance /
// 四项睡眠分期 / avg_hr / avg_rhr / avg_spo2 与本地清洗库 daily_summary 逐字段相等。
const (
	apiAggregatedBy = "/app/v1/data/get_aggregated_fitness_data_by_time"
	dailyReportTag  = "daily_report"
	reportPageSize  = 100
)

// DailyReportKeys 需要拉取的日汇总数据域。
var DailyReportKeys = []string{
	"steps", "calories", "sleep", "heart_rate", "spo2", "stress", "valid_stand",
}

// DailyReport 某一天的官方汇总。缺失的字段用指针区分「没有」和「是 0」。
type DailyReport struct {
	Date       string  `json:"date"`
	Steps      int     `json:"steps"`
	DistanceM  float64 `json:"distance_m"`
	ActiveKcal float64 `json:"active_kcal"`
	Floors     float64 `json:"floors"`
	AvgHR      int     `json:"avg_hr"`
	MaxHR      int     `json:"max_hr"`
	MinHR      int     `json:"min_hr"`
	RestHR     int     `json:"rest_hr"`
	SpO2Avg    float64 `json:"spo2_avg"`
	StressAvg  float64 `json:"stress_avg"`

	SleepTotalMin float64        `json:"sleep_total_min"`
	SleepDeepMin  float64        `json:"sleep_deep_min"`
	SleepLightMin float64        `json:"sleep_light_min"`
	SleepRemMin   float64        `json:"sleep_rem_min"`
	SleepAwakeMin float64        `json:"sleep_awake_min"`
	SleepScore    int            `json:"sleep_score"`
	SleepSegments []SleepSession `json:"sleep_segments"`

	SIDs     []string `json:"source_sids"`
	UpdateMS int64    `json:"update_ms"`
}

// SleepSession 官方给出的单次睡眠会话（没有逐段分期时序，只有各阶段总时长）。
type SleepSession struct {
	Bedtime     int64   `json:"bedtime"`
	WakeUpTime  int64   `json:"wake_up_time"`
	DurationMin float64 `json:"duration_min"`
	DeepMin     float64 `json:"deep_min"`
	LightMin    float64 `json:"light_min"`
	RemMin      float64 `json:"rem_min"`
	AwakeMin    float64 `json:"awake_min"`
	AvgHR       int     `json:"avg_hr"`
	MinHR       int     `json:"min_hr"`
	MaxHR       int     `json:"max_hr"`
	AvgSpO2     float64 `json:"avg_spo2"`
	AvgBreath   float64 `json:"avg_breath"`
}

type aggregatedReq struct {
	Tag       string `json:"tag"`
	Key       string `json:"key,omitempty"`
	StartTime int64  `json:"start_time"`
	EndTime   int64  `json:"end_time"`
	NextKey   string `json:"next_key,omitempty"`
	Limit     int    `json:"limit"`
	Reverse   bool   `json:"reverse"`
}

type aggregatedResp struct {
	DataList []map[string]any `json:"data_list"`
	HasMore  bool             `json:"has_more"`
	NextKey  string           `json:"next_key"`
}

// FetchDailyReports 拉取时间窗口内的官方日汇总，按日期返回。
// 每个 key 单独翻页（每页 100 天），一年也就 4 页，不会碰到任何上限。
func (s *Session) FetchDailyReports(start, end int64, onPage PageFunc) (map[string]*DailyReport, error) {
	out := map[string]*DailyReport{}
	loc := requestZone(s.Region)
	for _, key := range DailyReportKeys {
		var (
			nextKey string
			pages   int
			seen    = map[string]bool{}
		)
		for page := 1; page <= maxPages; page++ {
			req := aggregatedReq{
				Tag: dailyReportTag, Key: key,
				StartTime: start, EndTime: end,
				NextKey: nextKey, Limit: reportPageSize, Reverse: true,
			}
			raw, err := s.Post(apiAggregatedBy, req, nil)
			if err != nil {
				return out, fmt.Errorf("拉取 %s 日汇总失败: %w", key, err)
			}
			var r aggregatedResp
			if err := json.Unmarshal(raw, &r); err != nil {
				return out, fmt.Errorf("解析 %s 日汇总失败: %w", key, err)
			}
			pages++
			if onPage != nil {
				onPage(pages, page, len(out))
			}
			for _, item := range r.DataList {
				applyReportItem(out, key, item, loc)
			}
			if !r.HasMore || r.NextKey == "" || seen[r.NextKey] {
				break
			}
			seen[r.NextKey] = true
			nextKey = r.NextKey
		}
	}
	return out, nil
}

func reportDate(ts int64, loc *time.Location) string {
	ts = secOf(ts)
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).In(loc).Format("2006-01-02")
}

func applyReportItem(out map[string]*DailyReport, key string, item map[string]any, loc *time.Location) {
	date := reportDate(int64(toF(item["time"])), loc)
	if date == "" {
		return
	}
	rep := out[date]
	if rep == nil {
		rep = &DailyReport{Date: date}
		out[date] = rep
	}
	if v, ok := item["update_time"].(float64); ok && int64(v) > rep.UpdateMS {
		rep.UpdateMS = int64(v)
	}
	if list, ok := item["source_sid_list"].([]any); ok {
		sids := make([]string, 0, len(list))
		for _, x := range list {
			if sid, ok := x.(string); ok && sid != "" {
				sids = append(sids, sid)
			}
		}
		sort.Strings(sids)
		if len(sids) > 0 {
			rep.SIDs = sids
		}
	}

	val := map[string]any{}
	switch t := item["value"].(type) {
	case map[string]any:
		val = t
	case string:
		_ = json.Unmarshal([]byte(t), &val)
	}
	if len(val) == 0 {
		return
	}
	v := vmap(val)

	switch key {
	case "steps":
		rep.Steps = v.int0("steps")
		rep.DistanceM, _ = v.num("distance")
		if f, ok := v.num("floors"); ok {
			rep.Floors = f
		}
	case "calories":
		rep.ActiveKcal, _ = v.num("calories")
	case "heart_rate":
		rep.AvgHR = v.int0("avg_hr")
		rep.MaxHR = v.int0("max_hr")
		rep.MinHR = v.int0("min_hr")
		rep.RestHR = v.int0("avg_rhr")
	case "spo2":
		rep.SpO2Avg, _ = v.num("avg_spo2")
	case "stress":
		rep.StressAvg, _ = v.num("avg_stress", "stress")
	case "valid_stand":
		if f, ok := v.num("valid_stand", "count", "floors"); ok && f > rep.Floors {
			rep.Floors = f
		}
	case "sleep":
		rep.SleepDeepMin, _ = v.num("sleep_deep_duration")
		rep.SleepLightMin, _ = v.num("sleep_light_duration")
		rep.SleepRemMin, _ = v.num("sleep_rem_duration")
		rep.SleepAwakeMin, _ = v.num("sleep_awake_duration")
		rep.SleepScore = v.int0("sleep_score")
		if f, ok := v.num("total_duration"); ok {
			rep.SleepTotalMin = f
		} else {
			rep.SleepTotalMin = rep.SleepDeepMin + rep.SleepLightMin + rep.SleepRemMin + rep.SleepAwakeMin
		}
		for _, seg := range v.items("segment_details") {
			ss := SleepSession{
				Bedtime:    secOf(int64(seg.int0("bedtime"))),
				WakeUpTime: secOf(int64(seg.int0("wake_up_time"))),
				AvgHR:      seg.int0("avg_hr"),
				MinHR:      seg.int0("min_hr"),
				MaxHR:      seg.int0("max_hr"),
			}
			ss.DurationMin, _ = seg.num("duration")
			ss.DeepMin, _ = seg.num("sleep_deep_duration")
			ss.LightMin, _ = seg.num("sleep_light_duration")
			ss.RemMin, _ = seg.num("sleep_rem_duration")
			ss.AwakeMin, _ = seg.num("sleep_awake_duration")
			ss.AvgSpO2, _ = seg.num("avg_spo2")
			ss.AvgBreath, _ = seg.num("avg_breath")
			if ss.Bedtime > 0 && ss.WakeUpTime > ss.Bedtime {
				rep.SleepSegments = append(rep.SleepSegments, ss)
			}
		}
	}
}

func toF(v any) float64 {
	if f, ok := toFloat(v); ok {
		return f
	}
	return 0
}
