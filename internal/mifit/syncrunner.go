package mifit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// SyncWindow 同步时间窗口。
type SyncWindow struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	StartTS   int64  `json:"start_ts"`
	EndTS     int64  `json:"end_ts"`
	Days      int    `json:"days"`
}

// Manifest 是给下游（离线看板）用的清单文件。
type Manifest struct {
	SchemaVersion int            `json:"schema_version"`
	App           string         `json:"app"`
	UserID        string         `json:"user_id"`
	Region        string         `json:"region"`
	SyncedAt      string         `json:"synced_at"`
	Window        SyncWindow     `json:"window"`
	Incremental   bool           `json:"incremental"`
	Counts        map[string]int `json:"counts"`
	Files         []FileInfo     `json:"files"`
	Errors        []string       `json:"errors"`
	Truncated     []string       `json:"truncated"`
}

// SyncResult 返回给前端的结果。
type SyncResult struct {
	OK          bool           `json:"ok"`
	UserID      string         `json:"user_id"`
	StartedAt   string         `json:"started_at"`
	FinishedAt  string         `json:"finished_at"`
	ElapsedMS   int64          `json:"elapsed_ms"`
	Window      SyncWindow     `json:"window"`
	Incremental bool           `json:"incremental"`
	Counts      map[string]int `json:"counts"`
	Files       []FileInfo     `json:"files"`
	Errors      []string       `json:"errors"`
	Truncated   []string       `json:"truncated"`
	DataDir     string         `json:"data_dir"`
}

// SyncOptions 同步参数。
//   - StartTS > 0：按给定起点（增量水位线）拉取，EndTS 为空则到今天 23:59:59
//   - 否则按 Days 算一个自然日窗口
type SyncOptions struct {
	Days        int   `json:"days"`
	StartTS     int64 `json:"start_ts"`
	EndTS       int64 `json:"end_ts"`
	Incremental bool  `json:"incremental"`
}

func requestZone(region string) *time.Location {
	if region == "" || region == "cn" {
		return time.FixedZone("CST", 8*3600)
	}
	return time.UTC
}

// ProgressFunc 同步进度回调：pct 0~100，msg 为当前阶段的人话描述。
type ProgressFunc func(pct int, msg string)

// RunSync 按时间窗口拉取全部数据域并落盘到 synced_data/。
// progress 可为 nil；它在同步 goroutine 里被调用，用于驱动左下角的后台进度。
func RunSync(s *Session, opts SyncOptions, logf func(level, format string, args ...any), progress ProgressFunc) SyncResult {
	days := opts.Days
	if days < 1 {
		days = 7
	}
	if days > 365 {
		days = 365
	}
	if logf == nil {
		logf = func(string, string, ...any) {}
	}
	if progress == nil {
		progress = func(int, string) {}
	}
	progress(2, "正在连接小米云端…")

	started := time.Now()
	loc := requestZone(s.Region)
	today := time.Now().In(loc)
	endDay := time.Date(today.Year(), today.Month(), today.Day(), 23, 59, 59, 0, loc)
	var startDay time.Time
	if opts.StartTS > 0 {
		// 增量：起点由调用方按本地水位线给出，向下取整到当地零点，
		// 免得把跨零点那条睡眠切掉。
		st := time.Unix(secOf(opts.StartTS), 0).In(loc)
		startDay = time.Date(st.Year(), st.Month(), st.Day(), 0, 0, 0, 0, loc)
		if startDay.After(endDay) {
			startDay = endDay
		}
	} else {
		startDay = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(days - 1))
	}
	if opts.EndTS > 0 && opts.EndTS < endDay.Unix() {
		endDay = time.Unix(secOf(opts.EndTS), 0).In(loc)
	}
	days = int(endDay.Sub(startDay).Hours()/24) + 1

	win := SyncWindow{
		StartDate: startDay.Format("2006-01-02"),
		EndDate:   endDay.Format("2006-01-02"),
		StartTS:   startDay.Unix(),
		EndTS:     endDay.Unix(),
		Days:      days,
	}

	dir := DataDir()
	rawDir := filepath.Join(dir, "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		logf("error", "创建数据目录失败: %v", err)
	}

	res := SyncResult{
		Window:      win,
		Incremental: opts.Incremental,
		Counts:      map[string]int{},
		Files:       []FileInfo{},
		Errors:      []string{},
		Truncated:   []string{},
		DataDir:     dir,
		UserID:      s.UserID,
	}
	res.StartedAt = started.Format(time.RFC3339)

	mode := fmt.Sprintf("%d 天", days)
	if opts.Incremental {
		mode = "增量"
	}
	logf("info", "同步窗口 %s ~ %s（%s，按 %d 天切片），数据目录 %s",
		win.StartDate, win.EndDate, mode, SliceDays, dir)

	refreshed := false
	fetch := func(key string, label string) ([]vmap, error) {
		for attempt := 0; attempt < 2; attempt++ {
			pageHook := func(slice, page, got int) {
				if page == 1 || page%20 == 0 {
					logf("info", "%s 第 %d 片第 %d 页，累计 %d 条", label, slice, page, got)
				}
			}
			fr, err := s.FetchFitnessSliced(key, win.StartTS, win.EndTS, pageHook)
			if err == nil {
				if fr.Truncated {
					res.Truncated = append(res.Truncated, label)
					logf("warn", "%s 触发单页上限，只拉到部分数据（%d 页 / %d 条），最新一段可能缺失", label, fr.Pages, len(fr.Items))
				} else if fr.Pages > 0 {
					logf("info", "%s 共 %d 页 / %d 条（%d 片）", label, fr.Pages, len(fr.Items), fr.Slices)
				}
				return fr.Items, nil
			}
			if errors.Is(err, ErrAuthExpired) {
				// 账号已彻底失效，续期也没用，直接往上抛让整次同步熔断
				return nil, err
			}
			if errors.Is(err, ErrAuthRequired) && !refreshed {
				logf("warn", "登录态过期，正在用本地 passToken 静默续期…")
				refreshed = true
				if rerr := s.Refresh(); rerr != nil {
					logf("error", "登录态续期失败: %v", rerr)
					if IsAuthError(rerr) {
						return nil, ErrAuthExpired
					}
					return nil, rerr
				}
				logf("ok", "登录态续期成功")
				continue
			}
			return nil, err
		}
		return nil, errors.New("拉取失败")
	}

	gathered := map[string][]vmap{}
	total := len(HealthSources)
	// authFailed 一旦置位，后面的日汇总与运动记录请求全部跳过：
	// 票据已经废了，再往下请求只会连续刷同一类错误。
	authFailed := false
	for i, src := range HealthSources {
		if authFailed {
			break
		}
		progress(5+52*i/total, "正在拉取"+src.Label+"…")
		// steps / calories 汇总进同一个日表，日志里合并提示
		items, err := fetch(src.Key, src.Label)
		if err != nil {
			msg := fmt.Sprintf("%s 拉取失败：%v", src.Label, err)
			logf("error", "%s", msg)
			res.Errors = append(res.Errors, msg)
			if errors.Is(err, ErrAuthRequired) || errors.Is(err, ErrAuthExpired) {
				authFailed = true
				break
			}
			continue
		}
		gathered[src.Key] = items
		res.Counts[src.Key] = len(items)
		logf("ok", "%s：%d 条", src.Label, len(items))

		if _, err := writeDataset(rawDir, src.Key+".json", "raw_"+src.Key, items, len(items)); err != nil {
			logf("warn", "写入 raw/%s.json 失败: %v", src.Key, err)
		}
	}

	// 官方日汇总：手机 + 手环已经由服务端合并好，是 daily_summary 的第一口径
	var reportList []*DailyReport
	if !authFailed {
		progress(60, "正在拉取官方日汇总…")
		reports, rerr := s.FetchDailyReports(win.StartTS, win.EndTS, nil)
		if rerr != nil {
			msg := fmt.Sprintf("官方日汇总拉取失败：%v", rerr)
			logf("warn", "%s（日汇总将回退到原始切片聚合）", msg)
			res.Errors = append(res.Errors, msg)
		} else {
			reportList = make([]*DailyReport, 0, len(reports))
			for _, r := range reports {
				reportList = append(reportList, r)
			}
			sort.Slice(reportList, func(i, j int) bool { return reportList[i].Date < reportList[j].Date })
			res.Counts["daily_report"] = len(reportList)
			logf("ok", "官方日汇总：%d 天（步数/热量/睡眠分期以官方口径为准）", len(reportList))
			if _, err := writeDataset(rawDir, "daily_report.json", "raw_daily_report", reportList, len(reportList)); err != nil {
				logf("warn", "写入 raw/daily_report.json 失败: %v", err)
			}
		}
	}

	// 运动记录
	if !authFailed {
		progress(66, "正在拉取运动记录…")
		sports, err := s.FetchSportRecords(win.StartTS, win.EndTS, nil)
		if err != nil {
			msg := fmt.Sprintf("运动记录拉取失败：%v", err)
			logf("error", "%s", msg)
			res.Errors = append(res.Errors, msg)
		} else {
			gathered["sport_records"] = sports
			logf("ok", "运动记录：%d 条", len(sports))
			if _, err := writeDataset(rawDir, "sport_records.json", "raw_sport_records", sports, len(sports)); err != nil {
				logf("warn", "写入 raw/sport_records.json 失败: %v", err)
			}
		}
	}

	// ---------------- 生成清洗后的数据文件 ----------------
	progress(78, "正在整理数据文件…")
	addFile := func(fileName, typ string, records any, count int, key string) {
		info, err := writeDataset(dir, fileName, typ, records, count)
		if err != nil {
			logf("error", "写入 %s 失败: %v", fileName, err)
			res.Errors = append(res.Errors, fmt.Sprintf("写入 %s 失败：%v", fileName, err))
			return
		}
		res.Files = append(res.Files, info)
		if key != "" {
			res.Counts[key] = count
		}
	}

	if steps, ok := gathered["steps"]; ok {
		daily := NormalizeDaily(steps, gathered["calories"])
		addFile("daily_activity.json", "daily_activity", daily, len(daily), "daily_activity")
	}
	if hr, ok := gathered["heart_rate"]; ok {
		rows := NormalizeHeartRate(hr, "all")
		addFile("heart_rate.json", "heart_rate", rows, len(rows), "")
	}
	if rest, ok := gathered["resting_heart_rate"]; ok {
		rows := NormalizeHeartRate(rest, "resting")
		addFile("resting_heart_rate.json", "resting_heart_rate", rows, len(rows), "")
	}
	if sleep, ok := gathered["sleep"]; ok {
		all := NormalizeSleep(sleep)
		rows := PickBestSleep(all)
		dropped := len(all) - len(rows)
		if dropped > 0 {
			logf("info", "睡眠：%d 条原始记录，丢弃午睡/容器/重复后保留 %d 晚", len(all), len(rows))
		}
		addFile("sleep.json", "sleep", rows, len(rows), "")
	}
	if spo2, ok := gathered["spo2"]; ok {
		rows := NormalizeSpo2(spo2)
		addFile("spo2.json", "spo2", rows, len(rows), "")
	}
	if stress, ok := gathered["stress"]; ok {
		rows := NormalizeStress(stress)
		addFile("stress.json", "stress", rows, len(rows), "")
	}
	if weight, ok := gathered["weight"]; ok {
		rows := NormalizeBody(weight)
		addFile("body_measurements.json", "body_measurements", rows, len(rows), "")
	}
	if ahb, ok := gathered["abnormal_heart_beat"]; ok {
		rows := NormalizeAbnormalHR(ahb)
		addFile("abnormal_heart_beat.json", "abnormal_heart_beat", rows, len(rows), "")
	}
	if sports, ok := gathered["sport_records"]; ok {
		rows := NormalizeWorkouts(sports)
		addFile("workouts.json", "workouts", rows, len(rows), "")
	}
	if len(reportList) > 0 {
		addFile("daily_report.json", "daily_report", reportList, len(reportList), "")
	}

	finished := time.Now()
	res.OK = len(res.Errors) == 0
	res.FinishedAt = finished.Format(time.RFC3339)
	res.ElapsedMS = finished.Sub(started).Milliseconds()

	man := Manifest{
		SchemaVersion: 2,
		App:           "mifit-sync-go",
		UserID:        s.UserID,
		Region:        s.Region,
		SyncedAt:      finished.Format(time.RFC3339),
		Window:        win,
		Incremental:   opts.Incremental,
		Counts:        res.Counts,
		Files:         res.Files,
		Errors:        res.Errors,
		Truncated:     res.Truncated,
	}
	if _, err := writeJSON(dir, "manifest.json", man); err != nil {
		logf("warn", "写入 manifest.json 失败: %v", err)
	}
	progress(88, "正在写入看板数据库…")

	if len(res.Truncated) > 0 {
		logf("warn", "注意：%d 个数据域触发翻页上限，本轮不是完整数据（%v）", len(res.Truncated), res.Truncated)
	}
	if res.OK {
		logf("ok", "同步完成：%d 个数据文件，用时 %.1fs", len(res.Files), float64(res.ElapsedMS)/1000)
	} else {
		logf("warn", "同步完成但有 %d 项失败，已生成 %d 个数据文件", len(res.Errors), len(res.Files))
	}
	return res
}
