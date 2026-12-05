package dash

import (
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
