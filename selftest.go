package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"
)

// selfTestReport 自检结果（--selftest 模式写文件，便于无人值守验证）。
type selfTestReport struct {
	OK        bool           `json:"ok"`
	Timestamp string         `json:"timestamp"`
	ExeDir    string         `json:"exe_dir"`
	Config    string         `json:"config_exists"`
	QRBytes   int            `json:"qr_png_bytes"`
	QRStatus  string         `json:"qr_status"`
	Dashboard map[string]any `json:"dashboard"`
	Endpoints map[string]int `json:"endpoints"`
	Checks    []string       `json:"checks"`
	Errors    []string       `json:"errors"`
}

// runSelfTest 不创建任何窗口，验证：云端二维码接口 + 看板 API（含空态）。
func runSelfTest() {
	rep := selfTestReport{
		Timestamp: time.Now().Format(time.RFC3339),
		ExeDir:    mifit.AppDir(),
		Dashboard: map[string]any{},
		Endpoints: map[string]int{},
	}

	if _, err := os.Stat(mifit.ConfigPath()); err == nil {
		rep.Config = "present"
	} else {
		rep.Config = "absent"
	}
	rep.Checks = append(rep.Checks, "exe dir: "+mifit.AppDir())

	// 1) 云端二维码
	qr, err := mifit.StartQRLogin("cn")
	if err != nil {
		rep.Errors = append(rep.Errors, "start qr: "+err.Error())
	} else {
		rep.QRBytes = len(qr.PNG())
		status, msg, _, _ := qr.State()
		rep.QRStatus = string(status)
		rep.Checks = append(rep.Checks, fmt.Sprintf("qr png %d bytes, status=%s (%s)", rep.QRBytes, status, msg))
		qr.Stop()
	}

	// 2) 看板数据层（真实库或空态）
	dbPath := dash.ResolveDBPath(mifit.AppDir())
	st, err := dash.Open(dbPath)
	if err != nil {
		rep.Errors = append(rep.Errors, "open db: "+err.Error())
	} else {
		defer st.Close()
		api := &dash.API{Store: st}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if api.Handle(w, r) {
				return
			}
			w.WriteHeader(404)
		}))
		defer srv.Close()

		paths := []string{
			"/api/health", "/api/overview", "/api/calendar/dates",
			"/api/series/steps?days=7", "/api/series/heart_rate?hours=24",
			"/api/series/sleep?n=7", "/api/daily_goals", "/api/sport_records?days=3650",
			"/api/sport_types", "/api/login/status", "/api/keys",
		}
		for _, p := range paths {
			resp, err := http.Get(srv.URL + p)
			if err != nil {
				rep.Errors = append(rep.Errors, p+" → "+err.Error())
				continue
			}
			rep.Endpoints[p] = resp.StatusCode
			resp.Body.Close()
		}

		h := st.Health()
		rep.Dashboard = map[string]any{
			"db_path": st.Path(),
			"empty":   st.Empty(),
			"rows":    h["rows"],
			"counts":  h["counts"],
			"dates":   len(h["dates"].([]string)),
			"default": h["default_date"],
			"latest":  h["latest_daily_date"],
		}
		ov := st.Overview("")
		rep.Dashboard["overview_date"] = ov["date"]
		rep.Dashboard["steps_today"] = ov["steps_today"]
		rep.Dashboard["vital_count"] = ov["vital_count"]
		rep.Checks = append(rep.Checks, fmt.Sprintf(
			"dashboard api %d endpoints, db=%s rows=%v default=%v", len(paths), st.Path(), h["rows"], h["default_date"]))
	}

	// 3) 签名链路（无效凭据也应优雅报错而不是 panic）
	bogus := mifit.NewSession("0", "", "invalid", make([]byte, 16), "serviceToken=invalid", "cn")
	if _, err := bogus.FetchFitnessKey("steps", time.Now().Add(-24*time.Hour).Unix(), time.Now().Unix(), nil); err != nil {
		rep.Checks = append(rep.Checks, "signing path ok, server answered: "+err.Error())
	} else {
		rep.Checks = append(rep.Checks, "signing path ok, server answered without error (unexpected)")
	}

	badEndpoints := 0
	for _, code := range rep.Endpoints {
		if code != 200 {
			badEndpoints++
		}
	}
	rep.OK = len(rep.Errors) == 0 && badEndpoints == 0 &&
		rep.QRBytes > 500 && (rep.QRStatus == "waiting" || rep.QRStatus == "scanned")

	out := filepath.Join(os.TempDir(), "mifit_selftest.json")
	buf, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.WriteFile(out, buf, 0o644)
	fmt.Println(string(buf))
	if rep.OK {
		os.Exit(0)
	}
	os.Exit(1)
}
