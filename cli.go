package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"syncapp/internal/dash"
	"syncapp/internal/mifit"
	"syncapp/internal/pathx"
)

// runHeadlessSync 无窗口同步：给命令行 / 计划任务用。
//
// 走的是和界面完全相同的代码路径（历史底座 → 云端拉取 → 导入 → 重开看板库），
// 只是不创建窗口，结果以 JSON 打到 stdout。
// days <= 0 表示增量（从本地最新时间戳往前 24 小时重叠）。
func runHeadlessSync(days int) {
	out := map[string]any{"exe_dir": mifit.AppDir(), "days": days}
	dbPath := mifit.DBPath()
	fail := func(stage string, err error) {
		out["ok"] = false
		out["stage"] = stage
		out["error"] = err.Error()
		printJSON(out)
		os.Exit(1)
	}

	// 1) 历史底座：空库不被遮蔽
	hr, err := dash.EnsureHistory(pathx.ExeDir(), dbPath)
	if err != nil {
		fail("ensure_history", err)
	}
	out["history"] = hr

	// 2) 登录态
	sess, cfg, err := mifit.LoadConfig()
	if err != nil {
		fail("load_config", err)
	}
	if cfg.Expired {
		fail("load_config", fmt.Errorf("账号登录已过期，请先打开桌面端重新扫码"))
	}
	out["user_id"] = cfg.UserID

	// 3) 计算窗口：增量取本地水位线，减 24 小时重叠缓冲
	opts := mifit.SyncOptions{Days: days}
	if days <= 0 {
		opts.Days = 0
		opts.Incremental = true
		if st, oerr := dash.Open(dbPath); oerr == nil {
			if wm := st.Watermark(); wm > 0 {
				opts.StartTS = (wm - 24*3600*1000) / 1000
			}
			st.Close()
		}
		if opts.StartTS == 0 {
			opts.Days = 30
			opts.Incremental = false
		}
	}
	out["options"] = opts

	// 4) 拉取
	started := time.Now()
	res := mifit.RunSync(sess, opts, func(level, format string, args ...any) {
		fmt.Fprintf(os.Stderr, "[%s] %s\n", level, fmt.Sprintf(format, args...))
	}, func(pct int, msg string) {
		fmt.Fprintf(os.Stderr, "  %3d%% %s\n", pct, msg)
	})
	out["sync"] = res
	if !res.OK {
		fail("run_sync", fmt.Errorf("%v", res.Errors))
	}
	_ = mifit.SaveConfig(sess, "")

	// 5) 导入（含秒级时间戳清理与官方日汇总整行覆盖）
	imp, err := dash.ImportSynced(mifit.DataDir(), dbPath)
	if err != nil {
		fail("import", err)
	}
	out["import"] = imp
	out["elapsed_ms"] = time.Since(started).Milliseconds()

	// 6) 重开看板库确认可用
	st, err := dash.Open(dbPath)
	if err != nil {
		fail("open_store", err)
	}
	h := st.Health()
	out["health"] = map[string]any{
		"db":     st.Path(),
		"rows":   h["rows"],
		"counts": h["counts"],
		"dates":  len(h["dates"].([]string)),
	}
	st.Close()

	out["ok"] = true
	printJSON(out)
}

func printJSON(v any) {
	buf, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(buf))
}
