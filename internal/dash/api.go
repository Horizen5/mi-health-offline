package dash

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// API 把全部 /api 接口挂到一个 http.Handler 上（由 Wails AssetServer 中间件调用），
// 契约与 web_preview/local_server.py 保持一致，前端一行都不用改。
type API struct {
	Store *Store
	Hooks Hooks
}

// Hooks 让 API 能与主程序（登录态、同步）联动。
type Hooks struct {
	LoginStatus func() (userID string, sessionAt string, ok bool)
	SyncRunning func() bool
	TriggerSync func(days int) (map[string]any, error)
}

func qInt(q map[string][]string, key string, def int) int {
	if vs, ok := q[key]; ok && len(vs) > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(vs[0])); err == nil {
			return n
		}
	}
	return def
}

func qFloat(q map[string][]string, key string, def float64) float64 {
	if vs, ok := q[key]; ok && len(vs) > 0 {
		if f, err := strconv.ParseFloat(strings.TrimSpace(vs[0]), 64); err == nil {
			return f
		}
	}
	return def
}

func qStr(q map[string][]string, key string) string {
	if vs, ok := q[key]; ok && len(vs) > 0 {
		return strings.TrimSpace(vs[0])
	}
	return ""
}

func writeJSON(w http.ResponseWriter, code int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

// Handle 处理一次 /api 请求；返回 false 表示不是 /api 路径。
func (a *API) Handle(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/") && path != "/api" {
		return false
	}
	q := r.URL.Query()
	s := a.Store
	defer func() {
		if rec := recover(); rec != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "err": "内部错误"})
		}
	}()

	switch {
	case path == "/api/health":
		writeJSON(w, 200, s.Health())

	case path == "/api/overview":
		writeJSON(w, 200, s.Overview(qStr(q, "date")))

	case path == "/api/calendar/dates" || path == "/api/calendar":
		writeJSON(w, 200, s.CalendarDates())

	case strings.HasPrefix(path, "/api/series/"):
		key := strings.Trim(strings.TrimPrefix(path, "/api/series/"), "/")
		switch key {
		case "steps":
			writeJSON(w, 200, s.SeriesSteps(qStr(q, "date"), qInt(q, "days", 7)))
		case "sleep":
			writeJSON(w, 200, s.SeriesSleep(qStr(q, "date"), qInt(q, "n", 7)))
		default:
			writeJSON(w, 200, s.SeriesVital(qStr(q, "date"), key, qFloat(q, "hours", 24)))
		}

	case path == "/api/daily_goals":
		writeJSON(w, 200, s.DailyGoals(qStr(q, "date")))

	case path == "/api/metric":
		writeJSON(w, 200, s.MetricDetail(qStr(q, "metric"), qStr(q, "date"),
			qStr(q, "grain"), qStr(q, "compare")))

	case path == "/api/sport_records":
		writeJSON(w, 200, s.SportRecords(qStr(q, "date"), qInt(q, "days", 60), qStr(q, "type")))

	case path == "/api/sport_types":
		writeJSON(w, 200, s.SportTypes())

	case strings.HasPrefix(path, "/api/features/"):
		section := strings.Trim(strings.TrimPrefix(path, "/api/features/"), "/")
		writeJSON(w, 200, map[string]any{
			"ok": true, "section": section, "source": "mirror", "items": []any{},
			"fetchedAt":   time.Now().UnixMilli(),
			"emptyReason": "桌面版只读本机数据库，该模块属于云端功能，已整体下线。",
		})

	case path == "/api/sync/status":
		running := false
		if a.Hooks.SyncRunning != nil {
			running = a.Hooks.SyncRunning()
		}
		writeJSON(w, 200, map[string]any{"ok": true, "running": running, "result": nil, "offline": false})

	case path == "/api/sync":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "err": "请使用 POST 调用同步接口"})
			return true
		}
		days := qInt(q, "days", 30)
		if v := qStr(q, "days"); v == "all" {
			days = 0
		}
		if a.Hooks.TriggerSync == nil {
			writeJSON(w, 200, map[string]any{"ok": false, "err": "同步入口不可用"})
			return true
		}
		res, err := a.Hooks.TriggerSync(days)
		if err != nil {
			writeJSON(w, 200, map[string]any{"ok": false, "err": err.Error()})
			return true
		}
		writeJSON(w, 200, map[string]any{"ok": true, "result": res})

	case path == "/api/login/status":
		userID, sessionAt, ok := "", "", false
		if a.Hooks.LoginStatus != nil {
			userID, sessionAt, ok = a.Hooks.LoginStatus()
		}
		var uid any
		if userID != "" {
			uid = userID
		}
		var sa any
		if sessionAt != "" {
			sa = sessionAt
		}
		writeJSON(w, 200, map[string]any{"ok": true, "can_refresh": ok, "user_id": uid,
			"session_at": sa, "offline": false})

	case path == "/api/meta" || path == "/api/colors":
		writeJSON(w, 200, map[string]any{"ok": true, "colors": officialColors})

	case path == "/api/keys":
		writeJSON(w, 200, map[string]any{"keys": []string{"steps", "heart_rate", "spo2", "stress", "sleep"},
			"families": []string{"local"}})

	default:
		writeJSON(w, 404, map[string]any{"ok": false, "err": "未知接口 " + path})
	}
	return true
}

// Middleware 把 /api 请求截走，其余交给 Wails 静态资源服务。
func (a *API) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Handle(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}
