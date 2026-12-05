package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"
	"syncapp/internal/pathx"

	_ "modernc.org/sqlite"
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
	Profile   map[string]any `json:"profile"`
	Recon     map[string]any `json:"recon"`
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

	// 2) 历史底座：与启动流程走同一条路（无窗口也能验证空库不再遮蔽历史）
	dbPath := mifit.DBPath()
	if hr, herr := dash.EnsureHistory(pathx.ExeDir(), dbPath); herr != nil {
		rep.Errors = append(rep.Errors, "ensure history: "+herr.Error())
	} else {
		rep.Checks = append(rep.Checks, fmt.Sprintf("history: action=%s source=%s days=%d inserted=%v",
			hr.Action, hr.Source, hr.Days, hr.Inserted))
	}

	// 3) 看板数据层（真实库或空态）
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

	// 4) 签名链路（无效凭据也应优雅报错而不是 panic）
	bogus := mifit.NewSession("0", "", "invalid", make([]byte, 16), "serviceToken=invalid", "cn")
	if _, err := bogus.FetchFitnessKey("steps", time.Now().Add(-24*time.Hour).Unix(), time.Now().Unix(), nil); err != nil {
		rep.Checks = append(rep.Checks, "signing path ok, server answered: "+err.Error())
	} else {
		rep.Checks = append(rep.Checks, "signing path ok, server answered without error (unexpected)")
	}

	// 5) 账号资料：昵称 + 头像在线拉取 → 本地缓存 → data URI
	profileOK := false
	if cfg, err := mifit.ReadStoredConfig(); err == nil && cfg.UserID != "" {
		info := map[string]any{"user_id": cfg.UserID, "cached_nickname": cfg.Nickname}
		nick, icon, ferr := mifit.FetchUsersCard(cfg.UserID)
		switch {
		case ferr != nil:
			info["fetch_error"] = ferr.Error()
		default:
			info["nickname"] = nick
			info["avatar_url"] = icon
			if _, derr := mifit.DownloadAvatar(icon); derr != nil {
				info["download_error"] = derr.Error()
			} else {
				info["avatar_file"] = mifit.AvatarPath()
				if st, serr := os.Stat(mifit.AvatarPath()); serr == nil {
					info["avatar_bytes"] = st.Size()
				}
				if uri, aerr := mifit.AvatarDataURI(); aerr == nil {
					info["data_uri_bytes"] = len(uri)
					info["data_uri_prefix"] = uri[:min(len(uri), 34)]
					profileOK = true
				} else {
					info["data_uri_error"] = aerr.Error()
				}
				if serr := mifit.SaveProfile(cfg.UserID, nick, icon); serr != nil {
					info["save_error"] = serr.Error()
				}
			}
		}
		rep.Profile = info
		rep.Checks = append(rep.Checks, fmt.Sprintf(
			"account profile: nick=%v avatar=%v bytes data_uri=%v",
			info["nickname"], info["avatar_bytes"], info["data_uri_bytes"]))
	} else {
		rep.Checks = append(rep.Checks, "account profile: 未登录，跳过")
	}

	// 6) 数据对账：历史天数 / 步数 / 睡眠分期 / 秒级残留
	rep.Recon = runRecon(mifit.AppDir(), dbPath)
	if v, ok := rep.Recon["ok"].(bool); ok && !v {
		rep.Errors = append(rep.Errors, "recon 未通过：见 recon.issues")
	}
	if issues, ok := rep.Recon["issues"].([]string); ok {
		for _, s := range issues {
			rep.Checks = append(rep.Checks, "recon: "+s)
		}
	}

	badEndpoints := 0
	for _, code := range rep.Endpoints {
		if code != 200 {
			badEndpoints++
		}
	}
	rep.OK = len(rep.Errors) == 0 && badEndpoints == 0 &&
		rep.QRBytes > 500 && (rep.QRStatus == "waiting" || rep.QRStatus == "scanned") && profileOK

	out := filepath.Join(os.TempDir(), "mifit_selftest.json")
	buf, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.WriteFile(out, buf, 0o644)
	fmt.Println(string(buf))
	if rep.OK {
		os.Exit(0)
	}
	os.Exit(1)
}

// runRecon 核对三件事：
//  1. 可用日期是否恢复到 1900+ 天（历史底座进来了）
//  2. 关键两天的步数是否等于官方日汇总（不再把手机+手环相加）
//  3. 2026-12-04 的睡眠分期是否正确，且库里没有 10 位秒级时间戳残留
func runRecon(exeDir, dbPath string) map[string]any {
	out := map[string]any{"db": dbPath}
	issues := []string{}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		out["ok"] = false
		out["error"] = err.Error()
		return out
	}
	defer db.Close()

	var days int64
	var minD, maxD sql.NullString
	_ = db.QueryRow(`SELECT COUNT(*), MIN(date), MAX(date) FROM daily_summary WHERE date >= '2015-01-01'`).
		Scan(&days, &minD, &maxD)
	out["days"] = days
	out["min_date"] = minD.String
	out["max_date"] = maxD.String
	if days < 1900 {
		issues = append(issues, fmt.Sprintf("可用日期只有 %d 天，历史底座没并进来", days))
	}

	steps := map[string]int64{}
	for _, d := range []string{"2026-12-03", "2026-12-04"} {
		var v sql.NullInt64
		_ = db.QueryRow(`SELECT steps FROM daily_summary WHERE date=?`, d).Scan(&v)
		steps[d] = v.Int64
	}
	out["steps"] = steps

	type sleepCell struct {
		Total float64 `json:"total"`
		Deep  float64 `json:"deep"`
		Light float64 `json:"light"`
		Rem   float64 `json:"rem"`
		Awake float64 `json:"awake"`
		Score int64   `json:"score"`
	}
	var sl sleepCell
	_ = db.QueryRow(`SELECT COALESCE(sleep_total_min,0), COALESCE(sleep_deep_min,0),
		COALESCE(sleep_light_min,0), COALESCE(sleep_rem_min,0), COALESCE(sleep_awake_min,0),
		COALESCE(sleep_score,0) FROM daily_summary WHERE date='2026-12-04'`).
		Scan(&sl.Total, &sl.Deep, &sl.Light, &sl.Rem, &sl.Awake, &sl.Score)
	out["sleep_1204"] = sl

	var secVital, secSleep, secWork int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM vital_samples WHERE ts_ms < 100000000000`).Scan(&secVital)
	_ = db.QueryRow(`SELECT COUNT(*) FROM sleep_stages
		WHERE session_start_ms < 100000000000 OR start_ms < 100000000000`).Scan(&secSleep)
	_ = db.QueryRow(`SELECT COUNT(*) FROM workout_records WHERE start_ms < 100000000000`).Scan(&secWork)
	secTotal := secVital + secSleep + secWork
	out["seconds_residue"] = map[string]int64{"vital": secVital, "sleep": secSleep, "workout": secWork, "total": secTotal}
	if secTotal != 0 {
		issues = append(issues, fmt.Sprintf("仍有 %d 行 10 位秒级时间戳残留", secTotal))
	}

	// 官方口径：直接问云端 daily_report，与库里落的值对账
	if sess, _, cerr := mifit.LoadConfig(); cerr == nil {
		end := time.Now().In(time.FixedZone("CST", 8*3600))
		from := end.AddDate(0, 0, -4)
		if reps, rerr := sess.FetchDailyReports(from.Unix(), end.Unix(), nil); rerr == nil {
			official := map[string]any{}
			for _, d := range []string{"2026-12-03", "2026-12-04"} {
				if r, ok := reps[d]; ok {
					official[d] = map[string]any{
						"steps": r.Steps, "distance_m": r.DistanceM, "active_kcal": r.ActiveKcal,
						"sleep": map[string]float64{
							"deep": r.SleepDeepMin, "light": r.SleepLightMin,
							"rem": r.SleepRemMin, "awake": r.SleepAwakeMin,
						},
						"sleep_score": r.SleepScore,
						"sids":        r.SIDs,
					}
					var dbSteps int64
					_ = db.QueryRow(`SELECT COALESCE(steps,0) FROM daily_summary WHERE date=?`, d).Scan(&dbSteps)
					if int64(r.Steps) != dbSteps {
						issues = append(issues, fmt.Sprintf("%s 步数 %d ≠ 官方 %d", d, dbSteps, r.Steps))
					}
				}
			}
			out["official"] = official
			if r, ok := reps["2026-12-04"]; ok &&
				(r.SleepDeepMin != sl.Deep || r.SleepLightMin != sl.Light ||
					r.SleepRemMin != sl.Rem || r.SleepAwakeMin != sl.Awake) {
				issues = append(issues, fmt.Sprintf("12-04 睡眠分期 %.0f/%.0f/%.0f/%.0f ≠ 官方 %.0f/%.0f/%.0f/%.0f",
					sl.Deep, sl.Light, sl.Rem, sl.Awake,
					r.SleepDeepMin, r.SleepLightMin, r.SleepRemMin, r.SleepAwakeMin))
			}
		} else {
			out["official_error"] = rerr.Error()
		}
	}

	// 历史底座对照（只做展示，不参与判定）
	if hist := firstExisting(dash.HistoryCandidates(exeDir)); hist != "" && !sameFilePath(hist, dbPath) {
		if hdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(hist)+"?mode=ro"); err == nil {
			base := map[string]any{}
			for _, d := range []string{"2026-12-03", "2026-12-04"} {
				var v sql.NullInt64
				_ = hdb.QueryRow(`SELECT steps FROM daily_summary WHERE date=?`, d).Scan(&v)
				base[d] = v.Int64
			}
			out["base_steps"] = base
			out["base_db"] = hist
			hdb.Close()
		}
	}

	// issues 必须在追加完之后再挂到 map 上，否则 map 里存的是追加前的空切片
	out["issues"] = issues
	out["ok"] = len(issues) == 0
	return out
}

func firstExisting(paths []string) string {
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p
		}
	}
	return ""
}

func sameFilePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return strings.EqualFold(aa, bb)
}
