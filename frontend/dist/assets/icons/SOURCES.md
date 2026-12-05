# 图标来源清单（全部取自小米运动健康 APK，未重绘）

资源名由 `resources.arsc` 反查得到，文件直接从 `mi_health.apk` 解出后改名。
运动类型图标在 APK 内均有 `xxhdpi` / `night-xxhdpi` 两版，此处取日间版。

| 前端文件 | 原始资源名 | 来源 | 说明 |
|---|---|---|---|
| `app_logo.webp` | `ic_launch_logo_rounded_corner` | `res/bTA.webp` (7928 B) | App 启动图标（480×480，圆角） |
| `metric_step.webp` | `health_data_step` | `res/dpL.webp` (940 B) | 步数 |
| `metric_calorie.webp` | `health_data_calorie` | `res/HVG.webp` (1604 B) | 热量 |
| `metric_distance.webp` | `health_connect_distance` | `res/H6Y.webp` (1980 B) | 距离 |
| `metric_floors.webp` | `sport_data_climb_stairs` | `res/WLp.webp` (2266 B) | 楼层/爬楼 |
| `metric_heart.webp` | `health_data_rate_square` | `res/Lei.webp` (1824 B) | 心率 |
| `metric_spo2.webp` | `health_data_sao2_square` | `res/DQ2.webp` (1186 B) | 血氧 |
| `metric_sleep.webp` | `health_data_sleep_square` | `res/3Nj.webp` (1722 B) | 睡眠 |
| `metric_stress.webp` | `health_data_stress_square` | `res/po1.webp` (1438 B) | 压力 |
| `sport_common.webp` | `health_connect_common_type` | `res/YUn.webp` (2428 B) | 通用运动类型 |
| `sport_outdoor_running.webp` | `sport_data_run_outdoor` | `res/Tf5.webp` (2236 B) | 运动类型：outdoor_running |
| `sport_pool_swimming.webp` | `sport_data_swim_indoor` | `res/rcw.webp` (2152 B) | 运动类型：pool_swimming |
| `sport_outdoor_riding.webp` | `sport_data_cycling_outdoor` | `res/9jr.webp` (2400 B) | 运动类型：outdoor_riding |
| `sport_outdoor_walking.webp` | `sport_data_on_foot` | `res/VG6.webp` (2210 B) | 运动类型：outdoor_walking |
| `sport_outdoor_hiking.webp` | `sport_data_cross_country` | `res/3Tu.webp` (2250 B) | 运动类型：outdoor_hiking |
| `sport_football.webp` | `sport_data_football` | `res/P5j.webp` (2280 B) | 运动类型：football |
| `sport_badminton.webp` | `sport_data_badminton` | `res/huc.webp` (2204 B) | 运动类型：badminton |
| `sport_frisbee.webp` | `sport_data_frisbee` | `res/0KO.webp` (2318 B) | 运动类型：frisbee |
| `sport_free_training.webp` | `sport_data_free_activity` | `res/D6g.webp` (2138 B) | 运动类型：free_training |
| `sport_indoor_running.webp` | `sport_data_run_indoor` | `res/Cuq.webp` (2322 B) | 运动类型：indoor_running |
| `sport_rope_skipping.webp` | `sport_data_rope_skipping` | `res/3vj.webp` (2254 B) | 运动类型：rope_skipping |
| `sport_walking.webp` | `sport_data_walk_indoor` | `res/RqM.webp` (2180 B) | 运动类型：walking |
| `sport_indoor_riding.webp` | `sport_data_cycling_indoor` | `res/JTK.webp` (2316 B) | 运动类型：indoor_riding |
| `sport_strength_training.webp` | `sport_data_strength_training` | `res/rpH.webp` (2366 B) | 运动类型：strength_training |
| `sport_core_training.webp` | `sport_data_core_training` | `res/yGP.webp` (2206 B) | 运动类型：core_training |
| `sport_basketball.webp` | `sport_data_basketball` | `res/R1x.webp` (2214 B) | 运动类型：basketball |
| `sport_table_tennis.webp` | `sport_data_ping_pong` | `res/7Pu.webp` (2134 B) | 运动类型：table_tennis |
| `sport_tennis.webp` | `sport_data_tennis` | `res/xjf.webp` (2304 B) | 运动类型：tennis |
| `sport_yoga.webp` | `sport_data_yoga` | `res/DJN.webp` (2158 B) | 运动类型：yoga |
| `sport_elliptical_trainer.webp` | `sport_data_elliptical_machine` | `res/1So.webp` (2194 B) | 运动类型：elliptical_trainer |
| `sport_rowing.webp` | `sport_data_rowing_machine` | `res/nFy.webp` (2112 B) | 运动类型：rowing |
| `ui_close.svg` | `ic_clear_black_24.svg` | vector (264 B) | 关闭 |
| `ui_theme.svg` | `sport_ic_night_sunny_light.svg` | vector (431 B) | 主题切换（夜间月亮） |
| `ui_chevron_right.svg` | `electronic_scale_ic_right_arrow` | vector (304 B) | 右向 chevron（日历上一月/下一月） |
| `ui_chevron_down.svg` | `health_ic_arrow_down` | vector (316 B) | 下拉 chevron（年/月选择器） |

> 另有 4 个线性图标（日历、历史）原图留白过大，已按实际图形裁边后输出为 PNG，
> 裁边不重绘任何路径，仅去掉透明边（由 `scripts/crop_icons.mjs` 生成）：
>
> | 前端文件 | 原始资源名 | 原文件 |
> |---|---|---|
> | `ui_calendar_day.png` | `data_calendar_expand` | `res/cH7.webp` |
> | `ui_calendar_night.png` | `data_calendar_expand` | `res/oYu.webp` |
> | `ui_history_day.png` | `ui_common_ic_history` | `res/d3r.webp` |
> | `ui_history_night.png` | `ui_common_ic_history` | `res/ia3.png` |
