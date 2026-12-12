package dash

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStoreShutdownNilSafety(t *testing.T) {
	st, err := Open("")
	if err != nil {
		t.Fatalf("Open empty store: %v", err)
	}
	st.Shutdown()

	if res := st.Health(); res["ok"] != false {
		t.Fatalf("expected Health ok=false after Shutdown, got %v", res)
	}
	if res := st.CalendarDates(); res["ok"] != false {
		t.Fatalf("expected CalendarDates ok=false after Shutdown, got %v", res)
	}
	if res := st.Overview(""); res["ok"] != false {
		t.Fatalf("expected Overview ok=false after Shutdown, got %v", res)
	}
	if res := st.SeriesSteps("", 7); res["ok"] != false {
		t.Fatalf("expected SeriesSteps ok=false after Shutdown, got %v", res)
	}
	if res := st.SeriesSleep("", 7); res["ok"] != false {
		t.Fatalf("expected SeriesSleep ok=false after Shutdown, got %v", res)
	}
	if res := st.MetricDetail("sleep", "", "day", "heart_rate"); res["ok"] != false {
		t.Fatalf("expected MetricDetail sleep ok=false after Shutdown, got %v", res)
	}
	if res := st.MetricDetail("heart_rate", "", "day", "steps"); res["ok"] != false {
		t.Fatalf("expected MetricDetail heart_rate ok=false after Shutdown, got %v", res)
	}
}

func TestStoreNoDeadlockWithConcurrentReload(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "health.db")
	db, err := openRW(dbPath)
	if err != nil {
		t.Fatalf("openRW: %v", err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatalf("schemaSQL: %v", err)
	}
	_, _ = db.Exec(`INSERT INTO daily_summary (date, day_start_ms, steps, updated_at_ms) VALUES ('2026-12-10', 1796832000000, 5000, 1)`)
	_, _ = db.Exec(`INSERT INTO sleep_stages (date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid)
		VALUES ('2026-12-10', 1796835600000, 1796860800000, 'deep', 1796835600000, 1796846400000, 180, 'k1', 's1')`)
	db.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					_ = st.SeriesSleep("2026-12-10", 7)
					_ = st.MetricDetail("sleep", "2026-12-10", "day", "heart_rate")
					_ = st.MetricDetail("sleep", "2026-12-10", "week", "heart_rate")
					_ = st.MetricDetail("steps", "2026-12-10", "week", "calories")
					_ = st.MetricDetail("heart_rate", "2026-12-10", "day", "steps")
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if err := st.Reload(dbPath); err != nil {
					t.Errorf("Reload: %v", err)
				}
			}
		}()
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("deadlock detected during concurrent queries + Reload")
	}
}

func TestCSVCellFormulaEscapeAndZipExport(t *testing.T) {
	if got := csvCell("=CMD()"); got != "'=CMD()" {
		t.Fatalf("csvCell formula escape failed: %q", got)
	}
	if got := csvCell("-12.5"); got != "-12.5" {
		t.Fatalf("csvCell negative float should stay numeric: %q", got)
	}
	if got := csvCell("-A1"); got != "'-A1" {
		t.Fatalf("csvCell negative non-number should escape: %q", got)
	}
	if got := csvCell("+SUM(A1)"); got != "'+SUM(A1)" {
		t.Fatalf("csvCell + formula escape failed: %q", got)
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "health.db")
	db, err := openRW(dbPath)
	if err != nil {
		t.Fatalf("openRW: %v", err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatalf("schemaSQL: %v", err)
	}
	_, _ = db.Exec(`INSERT INTO daily_summary (date, day_start_ms, steps, source_sids, updated_at_ms) VALUES ('2026-12-10', 1796832000000, 1234, '=EVIL()', 1)`)
	defer db.Close()

	zipOut := filepath.Join(dir, "out.zip")
	if err := exportCSVZip(db, ExportResult{From: "2026-12-10", To: "2026-12-10"}, zipOut); err != nil {
		t.Fatalf("exportCSVZip: %v", err)
	}
	zr, err := zip.OpenReader(zipOut)
	if err != nil {
		t.Fatalf("zip.OpenReader: %v", err)
	}
	defer zr.Close()
	var found bool
	for _, f := range zr.File {
		if f.Name == "日汇总.csv" {
			rc, _ := f.Open()
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(rc)
			rc.Close()
			if !strings.Contains(buf.String(), "'=EVIL()") {
				t.Fatalf("expected escaped formula in CSV, got: %s", buf.String())
			}
			found = true
		}
	}
	if !found {
		t.Fatal("missing 日汇总.csv in zip")
	}
}

func TestSyncEndpointRequiresPost(t *testing.T) {
	st, err := Open("")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	api := &API{Store: st}
	req := httptest.NewRequest(http.MethodGet, "/api/sync", nil)
	rec := httptest.NewRecorder()
	if !api.Handle(rec, req) {
		t.Fatal("expected /api/sync to be handled")
	}
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET /api/sync, got %d", rec.Code)
	}
}
