package mifit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	SchemaVersion int        `json:"schema_version"`
	App           string     `json:"app"`
	UserID        string     `json:"user_id"`
	Region        string     `json:"region"`
	SyncedAt      string     `json:"synced_at"`
	Window        SyncWindow `json:"window"`
	Counts        map[string]int `json:"counts"`
	Files         []FileInfo `json:"files"`
	Errors        []string   `json:"errors"`
}

// SyncResult 返回给前端的结果。
type SyncResult struct {
	OK         bool           `json:"ok"`
	UserID     string         `json:"user_id"`
	StartedAt  string         `json:"started_at"`
	FinishedAt string         `json:"finished_at"`
	ElapsedMS  int64          `json:"elapsed_ms"`
	Window     SyncWindow     `json:"window"`
	Counts     map[string]int `json:"counts"`
	Files      []FileInfo     `json:"files"`
	Errors     []string       `json:"errors"`
	DataDir    string         `json:"data_dir"`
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
func RunSync(s *Session, days int, logf func(level, format string, args ...any), progress ProgressFunc) SyncResult {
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
	startDay := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -(days - 1))
	endDay := time.Date(today.Year(), today.Month(), today.Day(), 23, 59, 59, 0, loc)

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
		Window:  win,
		Counts:  map[string]int{},
		Files:   []FileInfo{},
		Errors:  []string{},
		DataDir: dir,
		UserID:  s.UserID,
	}
	res.StartedAt = started.Format(time.RFC3339)

	logf("info", "同步窗口 %s ~ %s（%d 天），数据目录 %s", win.StartDate, win.EndDate, days, dir)

	refreshed := false
	fetch := func(key string) ([]vmap, error) {
		for attempt := 0; attempt < 2; attempt++ {
			items, err := s.FetchFitnessKey(key, win.StartTS, win.EndTS, nil)
			if err == nil {
				return items, nil
			}
			if errors.Is(err, ErrAuthRequired) && !refreshed {
				logf("warn", "登录态过期，正在用本地 passToken 静默续期…")
				refreshed = true
				if rerr := s.Refresh(); rerr != nil {
					logf("error", "登录态续期失败: %v", rerr)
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
	for i, src := range HealthSources {
		progress(5+66*i/total, "正在拉取"+src.Label+"…")
		// steps / calories 汇总进同一个日表，日志里合并提示
		items, err := fetch(src.Key)
		if err != nil {
			msg := fmt.Sprintf("%s 拉取失败：%v", src.Label, err)
			logf("error", "%s", msg)
			res.Errors = append(res.Errors, msg)
			if errors.Is(err, ErrAuthRequired) {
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

	// 运动记录
	progress(73, "正在拉取运动记录…")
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
		rows := NormalizeSleep(sleep)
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

	finished := time.Now()
	res.OK = len(res.Errors) == 0
	res.FinishedAt = finished.Format(time.RFC3339)
	res.ElapsedMS = finished.Sub(started).Milliseconds()

	man := Manifest{
		SchemaVersion: 1,
		App:           "mifit-sync-go",
		UserID:        s.UserID,
		Region:        s.Region,
		SyncedAt:      finished.Format(time.RFC3339),
		Window:        win,
		Counts:        res.Counts,
		Files:         res.Files,
		Errors:        res.Errors,
	}
	if _, err := writeJSON(dir, "manifest.json", man); err != nil {
		logf("warn", "写入 manifest.json 失败: %v", err)
	}
	progress(88, "正在写入看板数据库…")

	if res.OK {
		logf("ok", "同步完成：%d 个数据文件，用时 %.1fs", len(res.Files), float64(res.ElapsedMS)/1000)
	} else {
		logf("warn", "同步完成但有 %d 项失败，已生成 %d 个数据文件", len(res.Errors), len(res.Files))
	}
	return res
}
