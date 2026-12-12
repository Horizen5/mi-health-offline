package dash

// 设置中心的数据能力：冷备份、外部库合并、库目录迁移、区间导出（CSV/MD/JSON）。

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ExportResult 导出结果，界面用来提示。
type ExportResult struct {
	Format   string `json:"format"`
	Path     string `json:"path"`
	From     string `json:"from"`
	To       string `json:"to"`
	Days     int    `json:"days"`
	Vital    int64  `json:"vital"`
	Sleep    int64  `json:"sleep"`
	Workouts int64  `json:"workouts"`
	Bytes    int64  `json:"bytes"`
	Note     string `json:"note,omitempty"`
}

func openRW(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(8000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Checkpoint 把 WAL 落进主文件，保证复制出来的 .db 是完整的单文件。
func Checkpoint(path string) error {
	db, err := openRW(path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// BackupDB 冷备份：checkpoint 之后整库复制到 outPath。
func BackupDB(dbPath, outPath string) (int64, error) {
	if dbPath == "" {
		return 0, fmt.Errorf("当前没有可备份的数据库")
	}
	if err := Checkpoint(dbPath); err != nil {
		return 0, fmt.Errorf("落盘 WAL 失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return 0, err
	}
	in, err := os.Open(dbPath)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	tmp := outPath + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, err := copyBuf(out, in)
	if err != nil {
		out.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, outPath); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

// MergeExternal 把外部 .db 无损并进主库（ATTACH + INSERT OR IGNORE，只补空缺）。
// 返回各表新增行数与合并后的总天数。
func MergeExternal(srcPath, targetPath string) (map[string]int64, int64, error) {
	inserted := map[string]int64{}
	if st, err := os.Stat(srcPath); err != nil || st.IsDir() {
		return inserted, 0, fmt.Errorf("找不到要导入的数据库")
	}
	if strings.EqualFold(filepath.Clean(srcPath), filepath.Clean(targetPath)) {
		return inserted, 0, fmt.Errorf("不能把库合并到它自己")
	}
	if err := Checkpoint(targetPath); err != nil {
		return inserted, 0, err
	}
	db, err := openRW(targetPath)
	if err != nil {
		return inserted, 0, err
	}
	defer db.Close()
	if _, err := db.Exec(schemaSQL); err != nil {
		return inserted, 0, err
	}
	if _, err := db.Exec(`ATTACH DATABASE ? AS imp`, srcPath); err != nil {
		return inserted, 0, fmt.Errorf("挂载外部库失败: %w", err)
	}
	defer func() { _, _ = db.Exec(`DETACH DATABASE imp`) }()

	tx, err := db.Begin()
	if err != nil {
		return inserted, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []struct{ table, sql string }{
		{"daily_summary", `INSERT OR IGNORE INTO main.daily_summary
			(date, day_start_ms, steps, distance_m, floors, calories, active_calories,
			 rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
			 sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids, updated_at_ms)
			SELECT date, day_start_ms, steps, distance_m, floors, calories, active_calories,
			 rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
			 sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids, updated_at_ms
			FROM imp.daily_summary WHERE date >= ?`},
		{"vital_samples", `INSERT OR IGNORE INTO main.vital_samples
			(date, ts_ms, metric_type, value, source_key, sid)
			SELECT date, ts_ms, metric_type, value, source_key, sid
			FROM imp.vital_samples WHERE date >= ? AND ts_ms >= 100000000000`},
		{"sleep_stages", `INSERT OR IGNORE INTO main.sleep_stages
			(date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid)
			SELECT date, session_start_ms, session_end_ms, stage, start_ms, end_ms, duration_min, session_key, sid
			FROM imp.sleep_stages WHERE date >= ? AND session_start_ms >= 100000000000`},
		{"workout_records", `INSERT OR IGNORE INTO main.workout_records
			(date, sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
			 avg_hr, max_hr, min_hr, steps, sport_type, avg_pace, avg_speed, train_effect, raw_json, sid)
			SELECT date, sport_key, category, start_ms, end_ms, duration_s, distance_m, calories,
			 avg_hr, max_hr, min_hr, steps, sport_type, avg_pace, avg_speed, train_effect, raw_json, sid
			FROM imp.workout_records WHERE date >= ? AND start_ms >= 100000000000`},
	}
	for _, s := range stmts {
		r, err := tx.Exec(s.sql, minValidDate)
		if err != nil {
			if strings.Contains(err.Error(), "no such") {
				continue // 外部库是更老的 schema，缺表/缺列就跳过这张
			}
			return inserted, 0, fmt.Errorf("合并 %s 失败: %w", s.table, err)
		}
		n, _ := r.RowsAffected()
		inserted[s.table] = n
	}
	if err := tx.Commit(); err != nil {
		return inserted, 0, err
	}
	var days int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM daily_summary WHERE date >= ?`, minValidDate).Scan(&days)
	return inserted, days, nil
}

// MoveToDir 把主库迁到新目录（dir\health.db），复制后校验行数，返回新路径。
// 调用方负责先关掉只读连接，再在成功后重新打开。
func MoveToDir(oldPath, dir string) (string, error) {
	if _, err := os.Stat(oldPath); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("当前尚无本地数据库可迁移，请先同步或导入数据")
		}
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	target := filepath.Join(dir, "health.db")
	if strings.EqualFold(filepath.Clean(target), filepath.Clean(oldPath)) {
		return target, nil
	}
	var before int64
	if db, err := openRW(oldPath); err == nil {
		_ = db.QueryRow(`SELECT COUNT(*) FROM daily_summary`).Scan(&before)
		_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		db.Close()
	}
	if _, err := BackupDB(oldPath, target); err != nil {
		return "", fmt.Errorf("复制数据库失败: %w", err)
	}
	// 校验：能打开、能查出日汇总行数，且与源库一致
	chk, err := sql.Open("sqlite", "file:"+filepath.ToSlash(target)+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return "", fmt.Errorf("校验新库失败: %w", err)
	}
	defer chk.Close()
	var after int64
	if err := chk.QueryRow(`SELECT COUNT(*) FROM daily_summary`).Scan(&after); err != nil {
		return "", fmt.Errorf("校验新库失败: %w", err)
	}
	if before > 0 && after != before {
		return "", fmt.Errorf("校验失败：新库日汇总 %d 行，原库 %d 行", after, before)
	}
	return target, nil
}

func copyBuf(dst *os.File, src *os.File) (int64, error) {
	buf := make([]byte, 1<<20)
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// ---------------------------------------------------------------- 区间导出

func normRange(from, to, fallbackTo string) (string, string, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if to == "" {
		to = fallbackTo
	}
	if from == "" {
		from = minValidDate
	}
	if !validDate(from) || !validDate(to) {
		return "", "", fmt.Errorf("日期格式应为 YYYY-MM-DD")
	}
	if from > to {
		from, to = to, from
	}
	return from, to, nil
}

// ExportData 把 [from,to] 区间的数据导出到 outPath。format = csv|md|json。
func ExportData(dbPath, from, to, format, outPath string) (ExportResult, error) {
	today := time.Now().In(tz8).Format("2006-01-02")
	from, to, err := normRange(from, to, today)
	if err != nil {
		return ExportResult{}, err
	}
	res := ExportResult{Format: format, Path: outPath, From: from, To: to}
	if _, err := os.Stat(dbPath); err != nil {
		return res, fmt.Errorf("数据库不存在")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return res, err
	}
	defer db.Close()
	db.SetMaxOpenConns(2)

	_ = db.QueryRow(`SELECT COUNT(*) FROM daily_summary WHERE date BETWEEN ? AND ?`, from, to).Scan(&res.Days)
	_ = db.QueryRow(`SELECT COUNT(*) FROM vital_samples WHERE date BETWEEN ? AND ?`, from, to).Scan(&res.Vital)
	_ = db.QueryRow(`SELECT COUNT(*) FROM sleep_stages WHERE date BETWEEN ? AND ?`, from, to).Scan(&res.Sleep)
	_ = db.QueryRow(`SELECT COUNT(*) FROM workout_records WHERE date BETWEEN ? AND ?`, from, to).Scan(&res.Workouts)

	switch format {
	case "csv":
		err = exportCSVZip(db, res, outPath)
	case "md":
		err = exportMarkdown(db, res, outPath)
	case "json":
		err = exportJSON(db, res, outPath)
	default:
		err = fmt.Errorf("不支持的导出格式 %s", format)
	}
	if err != nil {
		return res, err
	}
	if st, e := os.Stat(outPath); e == nil {
		res.Bytes = st.Size()
	}
	return res, nil
}

const csvBOM = "\xEF\xBB\xBF"

// csvCell 按 RFC4180 转义，并防御 Excel 公式注入（以 =/+/-/@/\t/\r 开头的非纯数字文本）。
func csvCell(s string) string {
	if s != "" {
		switch s[0] {
		case '=', '+', '@', '\t', '\r':
			s = "'" + s
		case '-':
			if _, err := strconv.ParseFloat(s, 64); err != nil {
				s = "'" + s
			}
		}
	}
	if strings.ContainsAny(s, ",\"\r\n") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

type csvSink interface {
	Write([]byte) (int, error)
}

func writeCSVRow(w csvSink, cells ...string) error {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(csvCell(c))
	}
	b.WriteString("\r\n")
	_, err := w.Write([]byte(b.String()))
	return err
}

func fmtTS(ms int64) string {
	return time.UnixMilli(ms).In(tz8).Format("2006-01-02 15:04:05")
}

func fnum(v sql.NullFloat64, d int) string {
	if !v.Valid {
		return ""
	}
	return strconv.FormatFloat(v.Float64, 'f', d, 64)
}

func inum(v sql.NullInt64) string {
	if !v.Valid {
		return ""
	}
	return strconv.FormatInt(v.Int64, 10)
}

func exportCSVZip(db *sql.DB, res ExportResult, outPath string) (retErr error) {
	tmpPath := outPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	closed := false
	defer func() {
		if !closed {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	// 1) 日汇总
	w, err := zw.Create("日汇总.csv")
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(csvBOM)); err != nil {
		return err
	}
	if err := writeCSVRow(w, "日期", "步数", "距离_km", "总热量_kcal", "活动热量_kcal", "楼层",
		"静息心率_bpm", "平均心率_bpm", "最高心率_bpm", "最低心率_bpm",
		"睡眠总时长_min", "深睡_min", "浅睡_min", "REM_min", "清醒_min", "睡眠评分",
		"血氧_%", "压力", "数据源设备"); err != nil {
		return err
	}
	rows, err := db.Query(`SELECT date, steps, distance_m, calories, active_calories, floors,
		rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
		sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids
		FROM daily_summary WHERE date BETWEEN ? AND ? ORDER BY date`, res.From, res.To)
	if err != nil {
		return err
	}
	for rows.Next() {
		var date string
		var steps, restHR, avgHR, maxHR, minHR, score sql.NullInt64
		var dist, cal, act, fl, tot, deep, light, rem, awake, spo2, stress sql.NullFloat64
		var sids sql.NullString
		if err := rows.Scan(&date, &steps, &dist, &cal, &act, &fl, &restHR, &avgHR, &maxHR, &minHR,
			&tot, &deep, &light, &rem, &awake, &score, &spo2, &stress, &sids); err != nil {
			rows.Close()
			return err
		}
		km := ""
		if dist.Valid {
			km = strconv.FormatFloat(dist.Float64/1000, 'f', 2, 64)
		}
		if err := writeCSVRow(w, date, inum(steps), km, fnum(cal, 1), fnum(act, 1), fnum(fl, 0),
			inum(restHR), inum(avgHR), inum(maxHR), inum(minHR),
			fnum(tot, 0), fnum(deep, 0), fnum(light, 0), fnum(rem, 0), fnum(awake, 0), inum(score),
			fnum(spo2, 1), fnum(stress, 0), sids.String); err != nil {
			rows.Close()
			return err
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// 2) 睡眠明细
	w, err = zw.Create("睡眠明细.csv")
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(csvBOM)); err != nil {
		return err
	}
	if err := writeCSVRow(w, "日期", "分期", "开始时间", "结束时间", "时长_min", "所属会话开始"); err != nil {
		return err
	}
	srows, err := db.Query(`SELECT date, stage, start_ms, end_ms, duration_min, session_start_ms
		FROM sleep_stages WHERE date BETWEEN ? AND ? ORDER BY date, start_ms`, res.From, res.To)
	if err != nil {
		return err
	}
	for srows.Next() {
		var date, stage string
		var start, end, sess int64
		var dur float64
		if err := srows.Scan(&date, &stage, &start, &end, &dur, &sess); err != nil {
			srows.Close()
			return err
		}
		if err := writeCSVRow(w, date, stageNameCN(stage), fmtTS(start), fmtTS(end),
			strconv.FormatFloat(dur, 'f', 0, 64), fmtTS(sess)); err != nil {
			srows.Close()
			return err
		}
	}
	if err := srows.Err(); err != nil {
		srows.Close()
		return err
	}
	srows.Close()

	// 3) 运动记录
	w, err = zw.Create("运动记录.csv")
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(csvBOM)); err != nil {
		return err
	}
	if err := writeCSVRow(w, "日期", "类型", "开始时间", "时长_min", "距离_km", "卡路里", "平均心率", "最高心率", "步数"); err != nil {
		return err
	}
	wrows, err := db.Query(`SELECT date, sport_key, start_ms, duration_s, distance_m, calories, avg_hr, max_hr, steps
		FROM workout_records WHERE date BETWEEN ? AND ? ORDER BY start_ms`, res.From, res.To)
	if err != nil {
		return err
	}
	for wrows.Next() {
		var date, key string
		var start int64
		var dur, steps, avgHR, maxHR sql.NullInt64
		var dist, cal sql.NullFloat64
		if err := wrows.Scan(&date, &key, &start, &dur, &dist, &cal, &avgHR, &maxHR, &steps); err != nil {
			wrows.Close()
			return err
		}
		durMin := ""
		if dur.Valid {
			durMin = strconv.FormatInt(dur.Int64/60, 10)
		}
		km := ""
		if dist.Valid {
			km = strconv.FormatFloat(dist.Float64/1000, 'f', 2, 64)
		}
		if err := writeCSVRow(w, date, key, fmtTS(start), durMin, km, fnum(cal, 1), inum(avgHR), inum(maxHR), inum(steps)); err != nil {
			wrows.Close()
			return err
		}
	}
	if err := wrows.Err(); err != nil {
		wrows.Close()
		return err
	}
	wrows.Close()

	// 4) 生理采样（可能几十万行，直接流式写）
	w, err = zw.Create("生理采样.csv")
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(csvBOM)); err != nil {
		return err
	}
	if err := writeCSVRow(w, "日期", "时间", "指标", "数值", "设备"); err != nil {
		return err
	}
	vrows, err := db.Query(`SELECT date, ts_ms, metric_type, value, sid
		FROM vital_samples WHERE date BETWEEN ? AND ? ORDER BY ts_ms`, res.From, res.To)
	if err != nil {
		return err
	}
	for vrows.Next() {
		var date, metric string
		var ts int64
		var v float64
		var sid sql.NullString
		if err := vrows.Scan(&date, &ts, &metric, &v, &sid); err != nil {
			vrows.Close()
			return err
		}
		if err := writeCSVRow(w, date, fmtTS(ts), metricNameCN(metric),
			strconv.FormatFloat(v, 'f', 1, 64), sid.String); err != nil {
			vrows.Close()
			return err
		}
	}
	if err := vrows.Err(); err != nil {
		vrows.Close()
		return err
	}
	vrows.Close()

	if err := zw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	closed = true
	return os.Rename(tmpPath, outPath)
}

func stageNameCN(s string) string {
	switch s {
	case "deep":
		return "深睡"
	case "light":
		return "浅睡"
	case "rem":
		return "REM"
	case "awake":
		return "清醒"
	}
	return s
}

func metricNameCN(s string) string {
	switch s {
	case "heart_rate":
		return "心率"
	case "resting_heart_rate":
		return "静息心率"
	case "spo2":
		return "血氧"
	case "stress":
		return "压力"
	}
	return s
}

type mdSleepAgg struct {
	deep, light, rem, awake, total float64
	nights                         int
}

func exportMarkdown(db *sql.DB, res ExportResult, outPath string) error {
	var (
		steps    sql.NullFloat64
		dist     sql.NullFloat64
		actCal   sql.NullFloat64
		restHR   sql.NullFloat64
		avgHR    sql.NullFloat64
		sleepTot sql.NullFloat64
		spo2     sql.NullFloat64
		stress   sql.NullFloat64
		days     int
	)
	_ = db.QueryRow(`SELECT SUM(steps), SUM(distance_m), SUM(active_calories), AVG(rest_hr),
		AVG(avg_hr), SUM(sleep_total_min), AVG(spo2_avg), AVG(stress_avg), COUNT(*)
		FROM daily_summary WHERE date BETWEEN ? AND ?`, res.From, res.To).
		Scan(&steps, &dist, &actCal, &restHR, &avgHR, &sleepTot, &spo2, &stress, &days)

	var agg mdSleepAgg
	_ = db.QueryRow(`SELECT SUM(CASE WHEN stage='deep' THEN duration_min ELSE 0 END),
		SUM(CASE WHEN stage='light' THEN duration_min ELSE 0 END),
		SUM(CASE WHEN stage='rem' THEN duration_min ELSE 0 END),
		SUM(CASE WHEN stage='awake' THEN duration_min ELSE 0 END),
		COUNT(DISTINCT date)
		FROM sleep_stages WHERE date BETWEEN ? AND ?`, res.From, res.To).
		Scan(&agg.deep, &agg.light, &agg.rem, &agg.awake, &agg.nights)

	var b strings.Builder
	fmt.Fprintf(&b, "# MiHealth Offline 数据报告\n\n")
	fmt.Fprintf(&b, "- 统计区间：%s ~ %s（共 %d 天）\n", res.From, res.To, days)
	fmt.Fprintf(&b, "- 生成时间：%s\n- 数据来源：本机健康数据库（离线，无云端请求）\n\n", time.Now().In(tz8).Format("2006-01-02 15:04"))

	b.WriteString("## 周期均值摘要\n\n")
	b.WriteString("| 指标 | 数值 |\n| --- | --- |\n")
	if steps.Valid && days > 0 {
		fmt.Fprintf(&b, "| 日均步数 | %s 步 |\n", numf(steps.Float64/float64(days), 0))
	}
	if dist.Valid && days > 0 {
		fmt.Fprintf(&b, "| 日均距离 | %s km |\n", numf(dist.Float64/1000/float64(days), 2))
	}
	if actCal.Valid && days > 0 {
		fmt.Fprintf(&b, "| 日均活动热量 | %s kcal |\n", numf(actCal.Float64/float64(days), 0))
	}
	if restHR.Valid {
		fmt.Fprintf(&b, "| 平均静息心率 | %s bpm |\n", numf(restHR.Float64, 0))
	}
	if avgHR.Valid {
		fmt.Fprintf(&b, "| 平均心率 | %s bpm |\n", numf(avgHR.Float64, 0))
	}
	if sleepTot.Valid && days > 0 {
		fmt.Fprintf(&b, "| 日均睡眠 | %s |\n", durText(sleepTot.Float64/float64(days)))
	}
	if spo2.Valid {
		fmt.Fprintf(&b, "| 平均血氧 | %s%% |\n", numf(spo2.Float64, 1))
	}
	if stress.Valid {
		fmt.Fprintf(&b, "| 平均压力 | %s |\n", numf(stress.Float64, 0))
	}
	b.WriteString("\n## 每日指标对比\n\n")
	b.WriteString("| 日期 | 步数 | 距离(km) | 活动热量 | 静息心率 | 睡眠 | 深睡 | REM | 血氧 | 压力 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")

	rows, err := db.Query(`SELECT date, steps, distance_m, active_calories, rest_hr,
		sleep_total_min, sleep_deep_min, sleep_rem_min, spo2_avg, stress_avg
		FROM daily_summary WHERE date BETWEEN ? AND ? ORDER BY date`, res.From, res.To)
	if err != nil {
		return err
	}
	for rows.Next() {
		var date string
		var st, restHR sql.NullInt64
		var dist, act, tot, deep, rem, spo2, stress sql.NullFloat64
		if err := rows.Scan(&date, &st, &dist, &act, &restHR, &tot, &deep, &rem, &spo2, &stress); err != nil {
			continue
		}
		km := ""
		if dist.Valid {
			km = numf(dist.Float64/1000, 2)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
			date, inum(st), km, fnum(act, 0), inum(restHR),
			durText(fnumOr(tot)), durText(fnumOr(deep)), durText(fnumOr(rem)),
			withPct(fnum(spo2, 1)), fnum(stress, 0))
	}
	rows.Close()

	b.WriteString("\n## 睡眠深浅比例\n\n")
	tot := agg.deep + agg.light + agg.rem + agg.awake
	if tot > 0 {
		pct := func(v float64) string { return numf(v/tot*100, 1) + "%" }
		fmt.Fprintf(&b, "- 统计到 %d 晚，合计 %s\n", agg.nights, durText(tot))
		fmt.Fprintf(&b, "- 深睡 %s（%s）\n", durText(agg.deep), pct(agg.deep))
		fmt.Fprintf(&b, "- 浅睡 %s（%s）\n", durText(agg.light), pct(agg.light))
		fmt.Fprintf(&b, "- REM %s（%s）\n", durText(agg.rem), pct(agg.rem))
		fmt.Fprintf(&b, "- 清醒 %s（%s）\n", durText(agg.awake), pct(agg.awake))
	} else {
		b.WriteString("- 该区间没有分期明细\n")
	}

	b.WriteString("\n## 说明\n\n")
	b.WriteString("- 步数 / 热量按官方日汇总口径，多设备同时间段取最大值后再累加，不是两台设备简单相加。\n")
	b.WriteString("- 睡眠分期为手环估算，深睡比例 15%~25% 属于常见区间。\n")
	b.WriteString("- 本报告由本地程序生成，不含任何上传行为。\n")

	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}

func numf(v float64, d int) string {
	return strconv.FormatFloat(v, 'f', d, 64)
}

func fnumOr(v sql.NullFloat64) float64 {
	if !v.Valid {
		return 0
	}
	return v.Float64
}

func withPct(s string) string {
	if s == "" {
		return ""
	}
	return s + "%"
}

func durText(min float64) string {
	if min <= 0 {
		return "—"
	}
	m := int(min + 0.5)
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

func exportJSON(db *sql.DB, res ExportResult, outPath string) error {
	payload := map[string]any{
		"ok":           true,
		"from":         res.From,
		"to":           res.To,
		"generated_at": time.Now().In(tz8).Format(time.RFC3339),
		"source":       "mi-health-offline (local db only)",
		"counts": map[string]int64{
			"days": int64(res.Days), "vital": res.Vital, "sleep": res.Sleep, "workouts": res.Workouts,
		},
	}

	// 日汇总
	daily := []map[string]any{}
	if rows, err := db.Query(`SELECT date, steps, distance_m, calories, active_calories, floors,
		rest_hr, avg_hr, max_hr, min_hr, sleep_total_min, sleep_deep_min, sleep_light_min,
		sleep_rem_min, sleep_awake_min, sleep_score, spo2_avg, stress_avg, source_sids
		FROM daily_summary WHERE date BETWEEN ? AND ? ORDER BY date`, res.From, res.To); err == nil {
		for rows.Next() {
			var date string
			var steps, restHR, avgHR, maxHR, minHR, score sql.NullInt64
			var dist, cal, act, fl, tot, deep, light, rem, awake, spo2, stress sql.NullFloat64
			var sids sql.NullString
			if rows.Scan(&date, &steps, &dist, &cal, &act, &fl, &restHR, &avgHR, &maxHR, &minHR,
				&tot, &deep, &light, &rem, &awake, &score, &spo2, &stress, &sids) != nil {
				continue
			}
			daily = append(daily, map[string]any{
				"date": date, "steps": steps.Int64, "distance_m": dist.Float64,
				"calories": cal.Float64, "active_calories": act.Float64, "floors": fl.Float64,
				"rest_hr": i64OrNil(restHR), "avg_hr": i64OrNil(avgHR),
				"max_hr": i64OrNil(maxHR), "min_hr": i64OrNil(minHR),
				"sleep_total_min": tot.Float64, "sleep_deep_min": deep.Float64,
				"sleep_light_min": light.Float64, "sleep_rem_min": rem.Float64,
				"sleep_awake_min": awake.Float64, "sleep_score": i64OrNil(score),
				"spo2_avg": spo2.Float64, "stress_avg": stress.Float64, "source_sids": sids.String,
			})
		}
		rows.Close()
	}
	payload["daily"] = daily

	// 睡眠分期
	sleep := []map[string]any{}
	if rows, err := db.Query(`SELECT date, stage, start_ms, end_ms, duration_min, session_start_ms
		FROM sleep_stages WHERE date BETWEEN ? AND ? ORDER BY date, start_ms`, res.From, res.To); err == nil {
		for rows.Next() {
			var date, stage string
			var start, end, sess int64
			var dur float64
			if rows.Scan(&date, &stage, &start, &end, &dur, &sess) != nil {
				continue
			}
			sleep = append(sleep, map[string]any{
				"date": date, "stage": stage, "start_ms": start, "end_ms": end,
				"duration_min": dur, "session_start_ms": sess,
			})
		}
		rows.Close()
	}
	payload["sleep"] = sleep

	// 运动
	workouts := []map[string]any{}
	if rows, err := db.Query(`SELECT date, sport_key, start_ms, end_ms, duration_s, distance_m,
		calories, avg_hr, max_hr, min_hr, steps FROM workout_records
		WHERE date BETWEEN ? AND ? ORDER BY start_ms`, res.From, res.To); err == nil {
		for rows.Next() {
			var date, key string
			var start int64
			var end, dur, steps, avgHR, maxHR, minHR sql.NullInt64
			var dist, cal sql.NullFloat64
			if rows.Scan(&date, &key, &start, &end, &dur, &dist, &cal, &avgHR, &maxHR, &minHR, &steps) != nil {
				continue
			}
			workouts = append(workouts, map[string]any{
				"date": date, "sport_key": key, "start_ms": start, "end_ms": end.Int64,
				"duration_s": dur.Int64, "distance_m": dist.Float64, "calories": cal.Float64,
				"avg_hr": i64OrNil(avgHR), "max_hr": i64OrNil(maxHR), "min_hr": i64OrNil(minHR),
				"steps": i64OrNil(steps),
			})
		}
		rows.Close()
	}
	payload["workouts"] = workouts

	// 生理采样：超过 40 万行就按步长抽稀，并明确写进 note
	const vitalCap = 400000
	vitals := []map[string]any{}
	stride := 1
	if res.Vital > vitalCap {
		stride = int(res.Vital/vitalCap) + 1
		payload["note"] = fmt.Sprintf("生理采样共 %d 条，超过上限，按每 %d 条取 1 条抽稀导出", res.Vital, stride)
	}
	if rows, err := db.Query(`SELECT date, ts_ms, metric_type, value, sid FROM (
			SELECT date, ts_ms, metric_type, value, sid,
				ROW_NUMBER() OVER (ORDER BY ts_ms) rn FROM vital_samples WHERE date BETWEEN ? AND ?
		) WHERE rn % ? = 0 ORDER BY ts_ms`, res.From, res.To, stride); err == nil {
		for rows.Next() {
			var date, metric string
			var ts int64
			var v float64
			var sid sql.NullString
			if rows.Scan(&date, &ts, &metric, &v, &sid) != nil {
				continue
			}
			vitals = append(vitals, map[string]any{
				"date": date, "ts_ms": ts, "metric_type": metric, "value": v, "sid": sid.String,
			})
		}
		rows.Close()
	}
	payload["vitals"] = vitals

	buf, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, buf, 0o644)
}
