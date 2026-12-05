// Package dash 提供看板所需的数据层：只读 SQLite 查询 + 与 upstream
// (web_preview/local_server.py) 完全一致的 JSON 契约。
//
// 数据源优先级（exe 同级优先，保证“同步完就能看到自己的数据”）：
//  1. <exe>/health.db                  —— 本程序扫码同步后导入的库
//  2. <exe>/synced_data/health.db      —— 同上（备用位置）
//  3. <自定义库路径> —— 离线看板那套库（只读复用）
//
// 三者都没有时，开一个内存库并建同样的空表，所有接口照常返回 0 / null /
// 空数组，看板自然呈现空态，而不是报错或跳去扫码页。
package dash

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	tzOffsetSeconds = 8 * 3600
	dayMS           = int64(86_400_000)
)

var tz8 = time.FixedZone("CST", tzOffsetSeconds)

// schema 与 clean_health.db 保持一致，方便直接复用同一份查询。
const schemaSQL = `
CREATE TABLE IF NOT EXISTS daily_summary (
  date TEXT PRIMARY KEY, day_start_ms INTEGER NOT NULL,
  steps INTEGER, distance_m REAL, floors REAL, calories REAL, active_calories REAL,
  rest_hr INTEGER, avg_hr INTEGER, max_hr INTEGER, min_hr INTEGER,
  sleep_total_min REAL, sleep_deep_min REAL, sleep_light_min REAL,
  sleep_rem_min REAL, sleep_awake_min REAL, sleep_score INTEGER,
  spo2_avg REAL, stress_avg REAL, source_sids TEXT, updated_at_ms INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS vital_samples (
  id INTEGER PRIMARY KEY AUTOINCREMENT, date TEXT NOT NULL, ts_ms INTEGER NOT NULL,
  metric_type TEXT NOT NULL, value REAL NOT NULL, source_key TEXT NOT NULL, sid TEXT,
  UNIQUE (metric_type, ts_ms)
);
CREATE TABLE IF NOT EXISTS sleep_stages (
  id INTEGER PRIMARY KEY AUTOINCREMENT, date TEXT NOT NULL,
  session_start_ms INTEGER NOT NULL, session_end_ms INTEGER NOT NULL,
  stage TEXT NOT NULL, start_ms INTEGER NOT NULL, end_ms INTEGER NOT NULL,
  duration_min REAL NOT NULL, session_key TEXT NOT NULL, sid TEXT,
  UNIQUE (session_start_ms, start_ms, stage)
);
CREATE TABLE IF NOT EXISTS workout_records (
  id INTEGER PRIMARY KEY AUTOINCREMENT, date TEXT NOT NULL, sport_key TEXT NOT NULL,
  category TEXT, start_ms INTEGER NOT NULL, end_ms INTEGER, duration_s INTEGER,
  distance_m REAL, calories REAL, avg_hr INTEGER, max_hr INTEGER, min_hr INTEGER,
  steps INTEGER, sport_type INTEGER, avg_pace REAL, avg_speed REAL, train_effect REAL,
  raw_json TEXT, sid TEXT, UNIQUE (sid, sport_key, start_ms)
);
CREATE TABLE IF NOT EXISTS etl_meta (key TEXT PRIMARY KEY, value TEXT);
-- 步数 / 热量的日内切片：按 30 分钟桶、跨设备取最大值后再累加。
-- 「日」视图的 00:00 ~ 24:00 分布靠它，没有这张表只能退回单根柱子。
CREATE TABLE IF NOT EXISTS step_slices (
  metric TEXT NOT NULL, ts_ms INTEGER NOT NULL, date TEXT NOT NULL,
  sid TEXT NOT NULL, value REAL NOT NULL,
  PRIMARY KEY (metric, ts_ms, sid)
);
CREATE INDEX IF NOT EXISTS idx_slice_date ON step_slices(date, metric);
-- 分日期/分指标查询的索引：历史底座合并进来以后 vital_samples 有 200 万行，
-- 没有这些索引，按日期聚合和脏数据清理都要全表扫，一次导入能卡几分钟。
CREATE INDEX IF NOT EXISTS idx_vital_date ON vital_samples(date, metric_type);
CREATE INDEX IF NOT EXISTS idx_vital_ts ON vital_samples(ts_ms);
CREATE INDEX IF NOT EXISTS idx_sleep_date ON sleep_stages(date);
CREATE INDEX IF NOT EXISTS idx_sleep_start ON sleep_stages(session_start_ms);
CREATE INDEX IF NOT EXISTS idx_work_date ON workout_records(date);
`

// Meta 库规模与可用日期索引（启动时只算轻量部分，全表计数留给首次接口调用）。
type Meta struct {
	Counts      map[string]int64
	Rows        int64
	LatestDaily string
	LatestVital string
	LatestSleep string
	DefaultDate string
	Dates       []string
	DBPath      string
	DBName      string
	DBSize      int64
	UserID      string
}

// countCache 全表计数只算一次：vital_samples 有上百万行，纯 Go 驱动扫一遍要几百毫秒，
// 绝不能放在窗口创建之前。
type countCache struct {
	mu     sync.Mutex
	done   bool
	rows   int64
	counts map[string]int64
}

// Store 一个只读看板库。
type Store struct {
	mu    sync.RWMutex
	db    *sql.DB
	path  string
	empty bool
	meta  *Meta
	cal   *calIndex
	cc    *countCache
	// qmu 保护「连接生命周期」：查询期间持读锁，Reload 换库时持写锁，
	// 保证不会在别人正在 Query 的时候把连接 Close 掉（否则报
	// sql: database is closed）。mu 只管指针，两者不嵌套成环。
	qmu sync.RWMutex
	// 增量同步水位线缓存
	wmMu sync.Mutex
	wmMS int64
	wmAt int64
}

type calSlot struct {
	Steps      int64 `json:"steps"`
	SleepMin   int64 `json:"sleep_min"`
	HasWorkout bool  `json:"has_workout"`
	HasVital   bool  `json:"has_vital"`
}

type calIndex struct {
	Dates      map[string]*calSlot
	MinDate    string
	MaxDate    string
	TotalDates int
	BuiltAt    string
}

// ResolveDBPath 按优先级找库；都找不到返回空串。
// 环境变量 MI_HEALTH_DB 可显式指定（与 web_preview/local_server.py 同名同义），
// 指定了但不存在时按空态处理，便于验证无数据时的界面。
func ResolveDBPath(exeDir string) string {
	if p := os.Getenv("MI_HEALTH_DB"); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p
		}
		return ""
	}
	cands := []string{
		filepath.Join(exeDir, "health.db"),
		filepath.Join(exeDir, "synced_data", "health.db"),
		`<自定义库路径>`,
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p
		}
	}
	return ""
}

// Open 打开看板库；path 为空时用内存库（空态）。
//
// 注意：这里只做「打开 + 轻量元信息」，不做任何全表 COUNT(*) 或
// vital_samples 聚合扫描——窗口要第一时间弹出来，重活留给窗口渲染完成后的
// 前端异步请求（见 ensureCounts）。
func Open(path string) (*Store, error) {
	s := &Store{path: path, cc: &countCache{}}
	if path == "" {
		s.empty = true
		db, err := sql.Open("sqlite", "file::memory:?cache=shared")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(schemaSQL); err != nil {
			db.Close()
			return nil, err
		}
		s.db = db
	} else {
		dsn := "file:" + filepath.ToSlash(path) + "?mode=ro&_pragma=query_only(1)"
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(4)
		if err := db.Ping(); err != nil {
			db.Close()
			return nil, fmt.Errorf("打开数据库失败 %s: %w", path, err)
		}
		s.db = db
		// 只读打开的库若缺表（用户手动放了个空文件），按空态处理
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='daily_summary'").Scan(&n); err != nil || n == 0 {
			db.Close()
			return Open("")
		}
	}
	s.refreshMeta()
	s.buildCalendar()
	return s, nil
}

// Reload 换库（同步导入完成后调用）。
//
// 换指针在 mu 里做，等在途查询结束（qmu 写锁）之后才 Close 旧连接。
// 旧实现直接 Close，前端正在拉 /api/series/* 时就会撞上
// `sql: database is closed`，图表偶发空白。
func (s *Store) Reload(path string) error {
	fresh, err := Open(path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.db
	s.db, s.path, s.empty = fresh.db, fresh.path, fresh.empty
	s.meta, s.cal, s.cc = fresh.meta, fresh.cal, &countCache{}
	s.mu.Unlock()

	s.qmu.Lock()
	if old != nil {
		old.Close()
	}
	s.qmu.Unlock()

	s.wmMu.Lock()
	s.wmMS, s.wmAt = 0, 0
	s.wmMu.Unlock()
	return nil
}

// lease 借出一个连接，用完必须调用 release。
// 持有期间 Reload 不会把它关掉。
func (s *Store) lease() (*sql.DB, func()) {
	s.qmu.RLock()
	s.mu.RLock()
	db := s.db
	s.mu.RUnlock()
	if db == nil {
		s.qmu.RUnlock()
		return nil, func() {}
	}
	return db, s.qmu.RUnlock
}

// Watermark 本地已入库的最新时间（毫秒）。
// 增量同步拿它减 24 小时当起点，比「固定拉 30 天」省掉 96% 的重复传输。
func (s *Store) Watermark() int64 {
	s.wmMu.Lock()
	defer s.wmMu.Unlock()
	if s.wmMS > 0 && time.Now().Unix()-s.wmAt < 30 {
		return s.wmMS
	}
	db, release := s.lease()
	defer release()
	if db == nil {
		return 0
	}
	var vital, daily int64
	_ = db.QueryRow(`SELECT COALESCE(MAX(ts_ms),0) FROM vital_samples WHERE ts_ms >= 100000000000`).Scan(&vital)
	_ = db.QueryRow(`SELECT COALESCE(MAX(day_start_ms),0) FROM daily_summary WHERE date >= ?`, minValidDate).Scan(&daily)
	// 日汇总的 day_start_ms 是当天零点，补一天才是「这天结束时」，
	// 否则当天新增的步数会被起点排除掉。
	if daily > 0 {
		daily += dayMS
	}
	wm := vital
	if daily > wm {
		wm = daily
	}
	s.wmMS, s.wmAt = wm, time.Now().Unix()
	return wm
}

// Path 当前库路径（空态为空串）。
func (s *Store) Path() string { return s.path }

// Dates 当前可用日期（旧 -> 新），供合并完成后打日志。
func (s *Store) Dates() []string {
	if m := s.getMeta(); m != nil {
		return m.Dates
	}
	return nil
}

// Empty 是否空态。
func (s *Store) Empty() bool { return s.empty }

// Shutdown 放掉连接并置空：迁移/覆盖数据库文件之前必须先调用，
// Windows 上删一个被别人打开的 db 会报 sharing violation。
func (s *Store) Shutdown() {
	s.qmu.Lock()
	s.mu.Lock()
	db := s.db
	s.db, s.path, s.empty = nil, "", true
	s.meta, s.cal = nil, nil
	s.mu.Unlock()
	if db != nil {
		db.Close()
	}
	s.qmu.Unlock()
}

// Close 关闭。
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		s.db.Close()
	}
}

func (s *Store) conn() *sql.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db
}

func (s *Store) getMeta() *Meta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.meta
}

// ---------------------------------------------------------------- 时间工具

func dayStartMs(d string) int64 {
	t, err := time.ParseInLocation("2006-01-02", d, tz8)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func dayEndMs(d string) int64 { return dayStartMs(d) + dayMS - 1 }

func todayStr() string { return time.Now().In(tz8).Format("2006-01-02") }

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func validDate(d string) bool {
	if len(d) != 10 || d[4] != '-' || d[7] != '-' {
		return false
	}
	_, err := time.ParseInLocation("2006-01-02", d, tz8)
	return err == nil
}

// PickDate 严格按前端传入的 ?date= 查询；缺省/非法才回落默认日期。
func (s *Store) PickDate(d string) string {
	d = strings.TrimSpace(d)
	if validDate(d) {
		return d
	}
	m := s.getMeta()
	if m != nil && m.DefaultDate != "" {
		return m.DefaultDate
	}
	return todayStr()
}

// ---------------------------------------------------------------- 元信息

// refreshMeta 只查 daily_summary（不足两千行，耗时 < 1ms）。
// 早期版本在这里 DISTINCT 扫 vital_samples 并做四次全表 COUNT(*)，200 多万行
// 要几百毫秒，直接拖死了窗口首屏。
func (s *Store) refreshMeta() {
	m := &Meta{Counts: map[string]int64{}}
	db, release := s.lease()
	defer release()
	if db == nil {
		return
	}

	avail := []string{}
	// 原来这里是 LIMIT 900，只够 2.5 年，历史底座并进来后 1900+ 天会被截掉。
	// 6000 天（16 年）足够覆盖任何真实使用，前端下拉是展开时才生成 DOM，不会拖慢首屏。
	if rows, err := db.Query(`SELECT date FROM daily_summary WHERE date >= ?
		ORDER BY date DESC LIMIT 6000`, minValidDate); err == nil {
		for rows.Next() {
			var d string
			if rows.Scan(&d) == nil {
				avail = append(avail, d)
			}
		}
		rows.Close()
	}
	_ = db.QueryRow(`SELECT COALESCE(MAX(date),'') FROM daily_summary WHERE date >= ?`, minValidDate).Scan(&m.LatestDaily)
	_ = db.QueryRow(`SELECT COALESCE(MAX(date),'') FROM daily_summary
		WHERE date >= ? AND (sleep_total_min IS NOT NULL OR sleep_score IS NOT NULL)`, minValidDate).Scan(&m.LatestSleep)
	_ = db.QueryRow(`SELECT COALESCE(MAX(date),'') FROM daily_summary
		WHERE date >= ? AND (avg_hr IS NOT NULL OR rest_hr IS NOT NULL
			OR spo2_avg IS NOT NULL OR stress_avg IS NOT NULL)`, minValidDate).Scan(&m.LatestVital)

	// 空库也给一个「今天」，让下拉框和看板骨架都有落点
	if len(avail) == 0 {
		avail = []string{todayStr()}
		m.DefaultDate = avail[0]
	} else {
		sort.Strings(avail)
		m.DefaultDate = m.LatestVital
		if m.DefaultDate == "" {
			m.DefaultDate = m.LatestDaily
		}
		if m.DefaultDate == "" {
			m.DefaultDate = avail[len(avail)-1]
		}
	}
	m.Dates = avail

	_ = db.QueryRow(`SELECT COALESCE(value,'') FROM etl_meta WHERE key='cuser_id'`).Scan(&m.UserID)
	m.DBPath = s.path
	if s.path != "" {
		m.DBName = filepath.Base(s.path)
		if st, err := os.Stat(s.path); err == nil {
			m.DBSize = st.Size()
		}
	}
	if rows := s.RowCount(); rows > 0 { // 已算过就直接带上，绝不在这里触发扫描
		m.Rows = rows
	}
	s.mu.Lock()
	s.meta = m
	s.mu.Unlock()
}

// counts 返回各表行数（只算一次）。首次调用会扫全表，必须等窗口渲染完之后
// 由前端异步请求触发，绝不能在 startup 里调用。
func (s *Store) counts() (map[string]int64, int64) {
	s.cc.mu.Lock()
	defer s.cc.mu.Unlock()
	if s.cc.done {
		return s.cc.counts, s.cc.rows
	}
	db, release := s.lease()
	defer release()
	if db == nil {
		return nil, 0
	}
	c := map[string]int64{}
	var rows int64
	for _, t := range []string{"daily_summary", "vital_samples", "sleep_stages", "workout_records"} {
		var n int64
		if err := db.QueryRow("SELECT COUNT(*) FROM " + t).Scan(&n); err == nil {
			c[t] = n
			rows += n
		}
	}
	s.cc.done, s.cc.counts, s.cc.rows = true, c, rows
	return c, rows
}

// EnsureCounts 供 Health 使用：返回（并缓存）全表计数。
func (s *Store) EnsureCounts() (map[string]int64, int64) { return s.counts() }

// RowCount 只读缓存，绝不触发扫描（左下角状态栏用）。
func (s *Store) RowCount() int64 {
	s.cc.mu.Lock()
	defer s.cc.mu.Unlock()
	return s.cc.rows
}

// RefreshMeta 强制重算元信息（同步导入后）。
func (s *Store) RefreshMeta() {
	s.refreshMeta()
	s.buildCalendar()
}

// buildCalendar 日历索引同样只扫 daily_summary + workout_records（都很小）。
// 「那天有没有体征采样」用日汇总里的聚合列推断，避免 GROUP BY vital_samples。
func (s *Store) buildCalendar() {
	idx := &calIndex{Dates: map[string]*calSlot{}}
	db, release := s.lease()
	defer release()
	if db == nil {
		return
	}
	slot := func(d string) *calSlot {
		e, ok := idx.Dates[d]
		if !ok {
			e = &calSlot{}
			idx.Dates[d] = e
		}
		return e
	}
	q := `SELECT date, COALESCE(steps,0), COALESCE(sleep_total_min,0),
		CASE WHEN avg_hr IS NOT NULL OR rest_hr IS NOT NULL OR max_hr IS NOT NULL
			OR spo2_avg IS NOT NULL OR stress_avg IS NOT NULL THEN 1 ELSE 0 END,
		CASE WHEN sleep_total_min IS NOT NULL OR sleep_score IS NOT NULL THEN 1 ELSE 0 END
		FROM daily_summary WHERE date >= ?`
	if rows, err := db.Query(q, minValidDate); err == nil {
		for rows.Next() {
			var d string
			var steps, sleepMin float64
			var hasVital, hasSleep int
			if rows.Scan(&d, &steps, &sleepMin, &hasVital, &hasSleep) == nil {
				e := slot(d)
				e.Steps = int64(steps)
				e.SleepMin = int64(math.Round(sleepMin))
				e.HasVital = hasVital == 1
			}
		}
		rows.Close()
	}
	if rows, err := db.Query(`SELECT DISTINCT date FROM workout_records WHERE date >= ?`, minValidDate); err == nil {
		for rows.Next() {
			var d string
			if rows.Scan(&d) == nil {
				slot(d).HasWorkout = true
			}
		}
		rows.Close()
	}
	keys := make([]string, 0, len(idx.Dates))
	for k := range idx.Dates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	idx.TotalDates = len(keys)
	if len(keys) > 0 {
		idx.MinDate, idx.MaxDate = keys[0], keys[len(keys)-1]
	}
	idx.BuiltAt = time.Now().In(tz8).Format("2006-01-02 15:04:05")
	s.mu.Lock()
	s.cal = idx
	s.mu.Unlock()
}

func (s *Store) getCal() *calIndex {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cal
}
