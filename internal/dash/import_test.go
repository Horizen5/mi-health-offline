package dash

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 造一份最小 synced_data，验证「同步结果 → health.db → 看板接口」整条链。
func TestImportSynced(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "synced_data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	day := time.Now().In(tz8).Format("2006-01-02")
	start := dayStartMs(day)

	write := func(name, typ string, records any) {
		buf, _ := json.Marshal(map[string]any{
			"type": typ, "generated_at": time.Now().Format(time.RFC3339), "count": 1, "records": records,
		})
		if err := os.WriteFile(filepath.Join(dataDir, name), buf, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("daily_activity.json", "daily_activity", []map[string]any{
		{"date": day, "steps": 8888, "distance_m": 6400.0, "active_kcal": 320.0},
	})
	write("heart_rate.json", "heart_rate", []map[string]any{
		{"ts": start + 3600_000, "bpm": 61},
		{"ts": start + 7200_000, "bpm": 89},
	})
	write("resting_heart_rate.json", "resting_heart_rate", []map[string]any{
		{"ts": start + 1800_000, "bpm": 55},
	})
	write("spo2.json", "spo2", []map[string]any{
		{"ts": start + 3_600_000, "spo2": 97},
	})
	write("stress.json", "stress", []map[string]any{
		{"ts": start + 3_600_000, "stress": 42},
	})
	write("sleep.json", "sleep", []map[string]any{
		{"date": day, "start_ts": start - 3_600_000, "end_ts": start + 7*3_600_000,
			"duration_min": 420, "asleep_min": 400, "awake_min": 20, "score": 82,
			"stages": map[string]int{"deep": 90, "light": 250, "rem": 60, "awake": 20}},
	})
	write("workouts.json", "workouts", []map[string]any{
		{"ts": start + 5*3_600_000, "type": "outdoor_running", "duration_min": 32,
			"distance_m": 5200.0, "calories": 290.0, "avg_hr": 148, "max_hr": 172, "steps": 5400},
	})

	dbPath := filepath.Join(dir, "health.db")
	res, err := ImportSynced(dataDir, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if res.Daily != 1 || res.Vital != 5 || res.Sleep != 1 || res.Workouts != 1 {
		t.Fatalf("导入计数异常: %+v", res)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ov := st.Overview(day)
	if ov["steps_today"] != int64(8888) {
		t.Fatalf("步数应为 8888，实际 %v", ov["steps_today"])
	}
	if ov["hr_last"] != int64(89) {
		t.Fatalf("最新心率应 89，实际 %v", ov["hr_last"])
	}
	if ov["rest_hr"] != int64(55) {
		t.Fatalf("静息心率应 55，实际 %v", ov["rest_hr"])
	}
	night, ok := ov["sleep_last"].(map[string]any)
	if !ok {
		t.Fatal("sleep_last 缺失")
	}
	if night["sleep_score"] != int64(82) {
		t.Fatalf("睡眠评分应 82，实际 %v", night["sleep_score"])
	}

	goals := st.DailyGoals(day)
	g := goals["items"].([]map[string]any)[0]["goals"].(map[string]any)
	if g["steps"].(map[string]any)["achieved"] != int64(8888) {
		t.Fatalf("目标步数未引用同步值: %v", g["steps"])
	}

	sport := st.SportRecords(day, 30, "")
	items := sport["items"].([]map[string]any)
	if len(items) != 1 || items[0]["_key"] != "outdoor_running" {
		t.Fatalf("运动记录导入异常: %v", items)
	}

	dates := st.CalendarDates()
	if !dates["dates"].(map[string]*calSlot)[day].HasWorkout {
		t.Fatal("日历索引未标记运动")
	}
}

// 真实云端给的是 10 位秒级时间戳。早期实现直接把它当毫秒喂给 time.UnixMilli，
// 1.79e9 变成 1970-01-22，看板日期下拉直接冒出 1970 年。这个用例把它钉死。
func TestImportSecondTimestamps(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "synced_data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const day = "2026-11-06"
	sec := dayStartMs(day) / 1000 // 秒级

	write := func(name string, records any) {
		buf, _ := json.Marshal(map[string]any{"count": 1, "records": records})
		if err := os.WriteFile(filepath.Join(dataDir, name), buf, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("heart_rate.json", []map[string]any{
		{"ts": sec + 60, "bpm": 68},
		{"ts": sec + 60*30, "bpm": 92},
	})
	write("spo2.json", []map[string]any{{"ts": sec + 120, "spo2": 96}})
	write("sleep.json", []map[string]any{
		{"date": day, "start_ts": sec - 3600, "end_ts": sec + 7*3600,
			"duration_min": 480, "asleep_min": 470, "awake_min": 10, "score": 85},
	})
	write("workouts.json", []map[string]any{
		{"ts": sec + 5*3600, "type": "outdoor_walking", "duration_min": 30,
			"distance_m": 3000.0, "calories": 150.0, "avg_hr": 120, "max_hr": 140},
	})

	dbPath := filepath.Join(dir, "health.db")
	if _, err := ImportSynced(dataDir, dbPath); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var n int64
	if err := raw.QueryRow(`SELECT COUNT(*) FROM vital_samples WHERE date < '2015-01-01'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("不应出现 1970 记录，实际 %d 条", n)
	}
	var badTS int64
	if err := raw.QueryRow(`SELECT COUNT(*) FROM vital_samples WHERE ts_ms < 100000000000`).Scan(&badTS); err != nil {
		t.Fatal(err)
	}
	if badTS != 0 {
		t.Fatalf("ts_ms 必须是毫秒，仍有 %d 条秒级", badTS)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ov := st.Overview(day)
	if ov["hr_last"] != int64(92) {
		t.Fatalf("当天最新心率应 92，实际 %v（日期算错就取不到）", ov["hr_last"])
	}
	if got := st.PickDate(""); got != day {
		t.Fatalf("默认日期应为 %s，实际 %s", day, got)
	}
	for _, d := range st.meta.Dates {
		if d < minValidDate {
			t.Fatalf("日期列表混进异常日期 %s", d)
		}
	}
	night, _ := ov["sleep_last"].(map[string]any)
	if night == nil || night["bedtime"] != (sec-3600) {
		t.Fatalf("睡眠入睡时间应按秒输出，实际 %v", night["bedtime"])
	}
}
