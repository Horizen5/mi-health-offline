/* ==========================================================================
   MiHealth Offline · 离线数据看板  —  前端逻辑
   全部数据来自本地 local_server.py（只读 clean_health.db），无任何云端请求。
   ========================================================================== */

const $ = (id) => document.getElementById(id);
const CSS = (k) => getComputedStyle(document.documentElement).getPropertyValue(k).trim();
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const isValidYMD = (s) => {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(s)) return false;
  const [y, m, d] = s.split('-').map(Number);
  const dt = new Date(Date.UTC(y, m - 1, d));
  return dt.getUTCFullYear() === y && dt.getUTCMonth() === m - 1 && dt.getUTCDate() === d;
};

/* ------------------------------------------------------------ 常量 */
const C = {
  step: '#86E54B',
  hr: '#F03E3E',
  sleep: '#C1ACFF',
  spo2: '#09D2DF',
  cal: '#FFC936',
  brand: '#FF6A00',
};

/* key 必须与 clean_health.db 的 sport_type 枚举一致，否则名称会退化成英文 */
const SPORT = {
  outdoor_running: ['户外跑步', 'g'], pool_swimming: ['泳池游泳', 'p'],
  outdoor_riding: ['户外骑行', 'g'], outdoor_walking: ['户外步行', ''],
  outdoor_hiking: ['户外徒步', 'g'], football: ['足球', 'p'],
  badminton: ['羽毛球', 'p'], frisbee: ['飞盘', ''], free_training: ['自由训练', ''],
  indoor_running: ['室内跑步', 'g'], rope_skipping: ['跳绳', 'w'], walking: ['步行', ''],
  indoor_riding: ['室内骑行', 'p'], strength_training: ['力量训练', 'w'],
  core_training: ['核心训练', 'w'],
  basketball: ['篮球', 'p'], table_tennis: ['乒乓球', 'p'], tennis: ['网球', 'g'],
  yoga: ['瑜伽', 'p'], elliptical_trainer: ['椭圆机', 'w'], rowing: ['划船机', ''],
};
/* 运动类型图标统一用一枚自有波形标记：原先按类型一一对应的位图来自第三方 App，
   已全部移除。行内的彩色徽章与类型名仍然区分不同运动。 */
const sportIcon = () => 'sport_all.webp';
const sportName = (k) => (SPORT[k] || [k, ''])[0];
const sportBadge = (k) => (SPORT[k] || ['', ''])[1];

/* ------------------------------------------------------------ 格式化 */
const pad = (n) => String(n).padStart(2, '0');
const fmtHM = (ms) => { const d = new Date(ms); return `${pad(d.getHours())}:${pad(d.getMinutes())}`; };
const fmtMD = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1}/${d.getDate()}`; };
const fmtMDHM = (ms) => { const d = new Date(ms); return `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}`; };
/* 运动记录跨年份，跨年时补上年份前缀 */
function fmtRecTime(sec) {
  const d = new Date(sec * 1000);
  const sameYear = STATE.year == null || d.getFullYear() === STATE.year;
  const md = `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  return sameYear ? md : `${d.getFullYear()}/${md}`;
}
const WEEK = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];

function dur(sec) {
  sec = Math.round(sec || 0);
  const h = Math.floor(sec / 3600), m = Math.round((sec % 3600) / 60);
  return h ? `${h} 小时 ${m} 分` : `${m} 分钟`;
}
const durMin = (m) => dur((m || 0) * 60);
const hm = (m) => { m = Math.round(m || 0); return `${Math.floor(m / 60)}h${pad(m % 60)}m`; };
const pace = (v) => { if (!v || v <= 0) return '—'; const m = Math.floor(v / 60), s = Math.round(v % 60); return `${m}'${pad(s)}"`; };
const km = (m) => (m >= 1000 ? (m / 1000).toFixed(2) + ' km' : (m ? Math.round(m) + ' m' : '—'));
const num = (v, d = 0) => (v == null ? '—' : Number(v).toLocaleString('zh-CN', { minimumFractionDigits: d, maximumFractionDigits: d }));

/* ------------------------------------------------------------ 主题 */
function applyTheme(t) {
  document.documentElement.dataset.theme = t;
  try { localStorage.setItem('mih-theme', t); } catch (e) {}
}
applyTheme((() => {
  /* 支持 ?theme=dark / ?theme=light 直接指定，便于截图与分享 */
  const forced = new URLSearchParams(location.search).get('theme');
  if (forced === 'dark' || forced === 'light') return forced;
  try { return localStorage.getItem('mih-theme') || (matchMedia('(prefers-color-scheme:dark)').matches ? 'dark' : 'light'); }
  catch (e) { return 'light'; }
})());

/* ------------------------------------------------------------ Chart.js 全局 */
if (window.Chart) {
  Chart.defaults.font.family = '"MiSans", -apple-system, "Segoe UI", "PingFang SC", sans-serif';
  Chart.defaults.font.size = 11.5;
  Chart.defaults.color = CSS('--mut');
  /* 一律用 Object.assign 合并。整体赋值会把 Chart.js 自带的
     delay / loop / fn 等字段冲掉：tooltip 会直接不弹，动画器还会在
     destroy 时抛 "_fn is not a function"。
     现在动画整体关掉：换日、悬停要的是「瞬间跟手」，缓动只会把每一帧
     都变成一次全画布重绘（250px 高的折线图逐帧重画 12~14 帧是纯浪费）。 */
  Chart.defaults.animation = false;
  Chart.defaults.animations = false;
  /* 窗口拖拽时 Chart.js 自带的 ResizeObserver 会连发几十次 resize，
     每次都要重算 scale 并清空画布。压到 150ms 合一帧。 */
  Chart.defaults.resizeDelay = 150;
  Chart.defaults.plugins.legend.display = false;
  Object.assign(Chart.defaults.plugins.tooltip, {
    displayColors: false, padding: 10, cornerRadius: 10,
    backgroundColor: 'rgba(20,22,28,.92)', titleFont: { weight: '600' }, bodyFont: { size: 12 },
  });
}

const charts = {};
function mk(id, cfg) {
  if (charts[id]) {
    /* destroy 偶尔会在动画 ticker 上抛 _fn is not a function，
       那属于 Chart.js 内部状态问题，不该连带整页渲染一起挂掉 */
    try { charts[id].destroy(); } catch (e) { /* 忽略 */ }
    delete charts[id];
  }
  const el = $(id);
  if (!el) return null;
  /* 一键关动画：柱状图、空态图、折线图全都在这里过一遍，
     不用逐个 cfg 去写 animation:false。 */
  cfg.options = cfg.options || {};
  if (cfg.options.animation === undefined) cfg.options.animation = false;
  if (cfg.options.animations === undefined) cfg.options.animations = false;
  charts[id] = new Chart(el, cfg);
  return charts[id];
}
function axis() {
  return {
    x: { grid: { display: false }, border: { display: false }, ticks: { color: CSS('--mut'), maxRotation: 0, autoSkipPadding: 16 } },
    y: { grid: { color: CSS('--bd2'), drawTicks: false }, border: { display: false }, ticks: { color: CSS('--mut'), maxTicksLimit: 5, padding: 6 } },
  };
}
function grad(id, hex, topAlpha = '40', bottomAlpha = '00') {
  const el = $(id);
  if (!el) return hex;
  const g = el.getContext('2d').createLinearGradient(0, 0, 0, el.parentElement.clientHeight || 250);
  g.addColorStop(0, hex + topAlpha);
  g.addColorStop(1, hex + bottomAlpha);
  return g;
}

/* ------------------------------------------------------------ 数据层 */
const api = (p) => fetch(p, { cache: 'no-store' }).then((r) => {
  if (!r.ok) throw new Error(`${p} → HTTP ${r.status}`);
  return r.json();
});
const qs = (o) => Object.entries(o).filter(([, v]) => v != null && v !== '').map(([k, v]) => `${k}=${encodeURIComponent(v)}`).join('&');

/* 失败要看得见：后端挂了不该表现成「点了没反应」 */
let toastTimer = 0;
function toast(html, ms = 3600) {
  const el = $('toast');
  if (!el) return;
  el.hidden = false;
  el.innerHTML = html;
  requestAnimationFrame(() => el.classList.add('on'));
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    el.classList.remove('on');
    setTimeout(() => { if (!el.classList.contains('on')) el.hidden = true; }, 220);
  }, ms);
}

/* #RRGGBB 明暗微调：k>0 变亮、k<0 变暗（Canvas 不认 color-mix，只能自己算） */
function shift(color, k) {
  const h = String(color).trim().replace('#', '');
  const n = h.length === 3 ? h.split('').map((c) => c + c).join('') : h;
  if (n.length !== 6) return color;
  const f = (v) => Math.max(0, Math.min(255, Math.round(k > 0 ? v + (255 - v) * k : v * (1 + k))));
  return `rgb(${f(parseInt(n.slice(0, 2), 16))},${f(parseInt(n.slice(2, 4), 16))},${f(parseInt(n.slice(4, 6), 16))})`;
}

const STATE = { date: null, dates: [], hours: 168, year: null, defaultDate: null, rows: 0 };

/* 弹窗打开时锁住背景滚动：滚轮一滑背后的看板就跟着走，弹窗看着像在抖。
   锁计数存在 body.dataset 上，壳层（shell.js）用的是同一套约定，互不打架。 */
function lockBodyScroll(on) {
  const b = document.body;
  const n = Math.max(0, (+b.dataset.scrollLock || 0) + (on ? 1 : -1));
  b.dataset.scrollLock = n;
  b.style.overflow = n > 0 ? 'hidden' : '';
}

/* ------------------------------------------------------------ 组件 */
function ring(label, icon, big, unit, val, target, color, metric) {
  const pct = target ? Math.min(100, Math.round((100 * val) / target)) : 0;
  const R = 32, CIRC = 2 * Math.PI * R, off = CIRC * (1 - pct / 100), over = pct >= 100;
  /* 四个环同样可以下钻：步数 / 热量 / 距离 / 楼层 各自有详情页 */
  const drill = metric
    ? ` data-metric="${metric}" tabindex="0" role="button" aria-label="${label} 详情"`
    : '';
  return `<div class="ring"${drill}>
    <svg viewBox="0 0 76 76" aria-hidden="true">
      <circle class="track" cx="38" cy="38" r="${R}"></circle>
      <circle class="val" cx="38" cy="38" r="${R}" stroke="${over ? C.step : color}"
        stroke-dasharray="${CIRC.toFixed(1)}" stroke-dashoffset="${off.toFixed(1)}"></circle>
    </svg>
    <div style="min-width:0">
      <div class="lab">${icon ? `<img class="ico" src="./assets/icons/${icon}" alt=""/>` : ''}${label}</div>
      <div class="big num">${num(big, unit === 'km' ? 2 : 0)}<span class="u">${unit}</span></div>
      <div class="tgt num">目标 ${num(target, unit === 'km' ? 1 : 0)} · <span class="pct ${over ? 'ok' : (pct >= 60 ? 'warn' : '')}">${pct}%</span></div>
    </div>
  </div>`;
}

function card(title, icon, value, unit, sub, deltaHtml, sparkSvg, metric) {
  const drill = metric
    ? ` data-metric="${metric}" tabindex="0" role="button" aria-label="${title} 详情"`
    : '';
  /* 可点击的提示只留一个右上角细线箭头，默认完全隐形：
     右下角那句「查看详情 ↗」是纯文字水印，压在留白上很生硬。 */
  const arrow = metric
    ? `<span class="goico" aria-hidden="true"><svg viewBox="0 0 14 14"><path d="M3.8 10.2L10.2 3.8M10.2 3.8H5M10.2 3.8v5.2" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg></span>`
    : '';
  return `<div class="card"${drill}>
    <div class="k">${icon ? `<img src="./assets/icons/${icon}" alt=""/>` : ''}${title}</div>
    <div class="v num">${value}<span class="u">${unit || ''}</span></div>
    ${deltaHtml || ''}${sub ? `<div class="x">${sub}</div>` : ''}${sparkSvg || ''}${arrow}
  </div>`;
}

function spark(vals, color) {
  if (!vals || vals.length < 2) return '';
  const w = 70, h = 26, mn = Math.min(...vals), mx = Math.max(...vals), r = mx - mn || 1;
  const p = vals.map((v, i) => `${((i / (vals.length - 1)) * w).toFixed(1)},${(h - ((v - mn) / r) * h).toFixed(1)}`).join(' ');
  return `<svg class="spark" viewBox="0 0 ${w} ${h}" aria-hidden="true"><polyline points="${p}" fill="none"
    stroke="${color}" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round"/></svg>`;
}

function deltaTag(now, prev, lowerBetter = false) {
  if (prev == null || !isFinite(prev) || prev === 0 || now == null) return '';
  const d = now - prev, pct = Math.round((100 * d) / prev), good = lowerBetter ? d < 0 : d > 0;
  if (Math.abs(pct) < 1) return `<div class="d"><span class="lb">与昨日持平</span></div>`;
  const cls = good ? 'ok' : 'bad';
  return `<div class="d"><span class="${cls}">${d > 0 ? '▲' : '▼'} ${Math.abs(pct)}%</span><span class="lb">较前一日</span></div>`;
}

/* ------------------------------------------------------------ 渲染：目标环 */
function renderRings(ov, goals) {
  const g = (goals && goals[0] && goals[0].goals) || {};
  const target = (k, fb) => (g[k] && g[k].target) || fb;
  $('rings').innerHTML =
    ring('步数', 'metric_step.webp', ov.steps_today || 0, '步', ov.steps_today || 0, target('steps', 10000), C.step, 'steps') +
    ring('热量', 'metric_calorie.webp', ov.calories_today || 0, 'kcal', ov.calories_today || 0, target('calories', 300), C.cal, 'calories') +
    ring('距离', 'metric_distance.webp', (ov.distance_today || 0) / 1000, 'km', (ov.distance_today || 0) / 1000, target('distance_km', 5), C.spo2, 'distance') +
    ring('楼层', 'metric_floors.webp', ov.floors_today || 0, '层', ov.floors_today || 0, target('floors', 10), C.sleep, 'floors');
}

/* ------------------------------------------------------------ 渲染：指标卡 */
function renderCards(ov, ctx) {
  const hr = ctx.hr || [], spo2 = ctx.spo2 || [];
  const hrVals = hr.map((x) => x.bpm).filter((v) => v != null);
  const spVals = spo2.map((x) => x.spo2).filter((v) => v != null);
  const sl = ov.sleep_last;

  /* 只留与第一排「当日目标」不重复的四张：步数 / 热量 / 距离 / 楼层
     已经在环形进度里，第二排再摆一遍纯属占位置。 */
  $('cards').innerHTML =
    card('静息心率', 'metric_heart.webp', ov.rest_hr ?? '—', 'bpm',
      ov.avg_hr ? `全天均值 ${ov.avg_hr} bpm` : '暂无当日均值', '', '', 'rest_hr') +

    card('最新心率', 'metric_heart.webp', ov.hr_last ?? '—', 'bpm',
      `区间 ${ov.hr_min ?? '—'} ~ ${ov.hr_max ?? '—'} bpm`,
      '', spark(hrVals.slice(-48), C.hr), 'heart_rate') +

    card('最新血氧', 'metric_spo2.webp', ov.spo2_last ?? '—', '%',
      `最低 ${ov.spo2_min ?? '—'}% · 共 ${spVals.length} 次采样`,
      '', spark(spVals.slice(-48), C.spo2), 'spo2') +

    card('最近睡眠', 'metric_sleep.webp', sl ? hm(sl.sleep_total_duration) : '—', '',
      sl ? `深睡 ${hm(sl.sleep_deep_duration)} · 评分 ${sl.sleep_score ?? '—'}` : '无睡眠记录',
      '', '', 'sleep');
}

/* ------------------------------------------------------------ 渲染：柱状图
   步数图与「近 14 天对比」共用一套逻辑：
   - 悬停弹出 DOM 气泡：完整日期 + 步数 + 活动热量 + 距离，其余柱子压暗
   - 点击任意柱子直接把看板切到那一天
   气泡为什么自己画：Chart.js 自带的 canvas tooltip 依赖动画帧把 opacity 从 0
   补到 1，实测在这个页面里卡在 0.06 上不去，等于看不见；DOM 版没有这个隐患，
   文字也更清晰（canvas 里的小字在高分屏上会糊）。
   ------------------------------------------------------------------ */

let _tipEl = null;
function tipEl() {
  if (!_tipEl) {
    _tipEl = document.createElement('div');
    _tipEl.className = 'ctip';
    _tipEl.hidden = true;
    document.body.appendChild(_tipEl);
  }
  return _tipEl;
}

function hideTip() {
  const t = tipEl();
  t.hidden = true;
  t.classList.remove('on');
}

function showTip(it, chart, idx, hint) {
  const t = tipEl();
  const pt = chart.getDatasetMeta(0).data[idx];
  if (!pt) return hideTip();

  const wd = WEEK[parseYMD(it.date).getDay()];
  const kcal = it.active_calories > 0 ? it.active_calories : it.calories;
  const dm = it.distance_m;
  const dist = dm == null ? '—' : (dm >= 1000 ? (dm / 1000).toFixed(2) + ' km' : Math.round(dm) + ' m');
  t.innerHTML =
    `<div class="t">${it.date}<span>${wd}</span></div>
     <div class="r"><span class="k">步数</span><b>${num(it.steps)}</b><i>步</i></div>
     <div class="r"><span class="k">活动热量</span><b>${kcal == null ? '—' : num(kcal)}</b><i>kcal</i></div>
     <div class="r"><span class="k">距离</span><b>${dm == null ? '—' : (dm >= 1000 ? (dm / 1000).toFixed(2) : Math.round(dm))}</b><i>${dm >= 1000 ? 'km' : 'm'}</i></div>
     ${hint === false ? '' : '<div class="h">点击切到这一天</div>'}`;

  t.hidden = false;
  const r = chart.canvas.getBoundingClientRect();
  const bw = t.offsetWidth, bh = t.offsetHeight;
  let x = r.left + pt.x;
  let y = r.top + pt.y - 10;
  x = Math.max(10 + bw / 2, Math.min(window.innerWidth - 10 - bw / 2, x));
  y = Math.max(bh + 12, y);                    // 别顶出屏幕
  t.style.left = x + 'px';
  t.style.top = y + 'px';
  t.classList.add('on');
}

function renderBars(id, items, o = {}) {
  const host = $(id).parentElement;
  host.querySelectorAll('.empty').forEach((e) => e.remove());
  if (!items || !items.length) {
    host.insertAdjacentHTML('beforeend', '<div class="empty">该区间暂无步数数据</div>');
    mk(id, { type: 'bar', data: { labels: [], datasets: [] } });
    return;
  }

  const vals = items.map((x) => x.steps || 0);
  const avg = Math.round(vals.reduce((a, c) => a + c, 0) / vals.length);
  const base = o.base || C.step;
  /* 着色只看「这天有没有记录」：有步数一律品牌绿，和左边那张步数图同色；
     步数为 0（未佩戴 / 无数据）才给浅灰占位。
     原来近 14 天按「高于 / 低于日均」分双色，2230 与 2350 两根柱几乎一样高
     却一灰一绿，看着像数据错了，日均线比染色更能说明达标与否。 */
  const zero = CSS('--bd');
  const baseArr = vals.map((v) => (v > 0 ? base : zero));
  const hot = shift(base, -0.18);   // 悬停：实心主色加深，灰柱也能被点亮

  /* 日均参考线：4px/4px 浅灰虚线 + 右端上方一行小字。
     自己画而不是塞 annotation 依赖，也不写进 data ——
     它不参与命中测试，点柱子、悬停气泡都不受影响。 */
  const avgLine = o.showAvg ? {
    id: 'avgLine',
    afterDatasetsDraw(chart) {
      const { ctx, chartArea, scales } = chart;
      if (!chartArea || !avg) return;
      const y = scales.y.getPixelForValue(avg);
      if (!(y > chartArea.top + 1 && y < chartArea.bottom)) return;
      ctx.save();
      ctx.setLineDash([4, 4]);
      ctx.lineWidth = 1;
      ctx.strokeStyle = CSS('--mut');
      ctx.globalAlpha = 0.45;
      ctx.beginPath();
      ctx.moveTo(chartArea.left, y);
      ctx.lineTo(chartArea.right, y);
      ctx.stroke();
      ctx.restore();

      /* 小字压在虚线右端上方、右对齐收进绘图区。
         右端那几根柱子常常穿过这条线，纯文字会跟绿色柱糊在一起，
         先垫一层同色底再写字，深浅两套主题都读得清。 */
      ctx.save();
      const txt = `日均 ${num(avg)}`;
      ctx.font = '11px "MiSans", system-ui, sans-serif';
      const tw = ctx.measureText(txt).width;
      const padX = 4, bx = chartArea.right - 4 - tw - padX * 2, by = y - 6 - 15;
      ctx.globalAlpha = 0.92;
      ctx.fillStyle = CSS('--panel') || '#fff';
      ctx.beginPath();
      if (ctx.roundRect) ctx.roundRect(bx, by, tw + padX * 2, 15, 4);
      else ctx.rect(bx, by, tw + padX * 2, 15);
      ctx.fill();
      ctx.globalAlpha = 1;
      ctx.textAlign = 'right';
      ctx.textBaseline = 'middle';
      ctx.fillStyle = CSS('--mut');
      ctx.fillText(txt, chartArea.right - 4 - padX, by + 7.5);
      ctx.restore();
    },
  } : null;

  const chart = mk(id, {
    type: 'bar',
    plugins: avgLine ? [avgLine] : [],
    data: {
      labels: items.map((x) => fmtMD(x._t)),
      datasets: [{
        data: vals,
        backgroundColor: baseArr,
        hoverBackgroundColor: baseArr.map(() => hot),
        borderRadius: 6, maxBarThickness: o.thick || 26, borderSkipped: false,
        /* 0 步的日期数据就是 0，柱高本来为零；给个 4px 下限让它留一根
           浅灰短柱，看得出「这天没戴表」，而不是整格空白。 */
        minBarLength: 4,
      }],
    },
    options: {
      responsive: true, maintainAspectRatio: false,
      interaction: { mode: 'index', intersect: false },
      /* 这里只做两件事：换光标、弹气泡。
         绝不在事件里改 dataset 颜色再手动 draw/render —— 那会把 Chart.js 的
         动画器搞坏，下一次 destroy 时抛 "_fn is not a function"，
         导致换日之后整页卡片停在旧数据。柱子高亮交给 hoverBackgroundColor。 */
      onHover: (evt, els, ch) => {
        ch.canvas.style.cursor = els.length ? 'pointer' : 'default';
        const i = els.length ? els[0].index : -1;
        if (i < 0) return hideTip();
        showTip(items[i], ch, i, o.hint);
      },
      onClick: (evt, els) => {
        const i = els.length ? els[0].index : -1;
        const it = i >= 0 ? items[i] : null;
        if (it && it.date) goToDate(it.date, { from: 'chart' });
      },
      plugins: { tooltip: { enabled: false } },   // 用上面的 DOM 气泡代替
      scales: {
        ...axis(),
        y: {
          ...axis().y, beginAtZero: true,
          ticks: { color: CSS('--mut'), maxTicksLimit: 5, callback: (v) => (v >= 1000 ? v / 1000 + 'k' : v) },
        },
      },
    },
  });

  if (chart) {
    chart.canvas.addEventListener('mouseleave', hideTip);
  }

  return { total: vals.reduce((a, c) => a + c, 0), avg, n: items.length };
}

function renderSteps(items) {
  const r = renderBars('cSteps', items, { base: C.step, thick: 26 });
  $('tagSteps').textContent = r ? `近 ${r.n} 天 · 合计 ${num(r.total)} 步 · 日均 ${num(r.avg)}` : '';
}

function renderWeek(items) {
  const r = renderBars('cWeek', items, { base: C.step, thick: 20, showAvg: true });
  $('tagWeek').textContent = r ? `日均 ${num(r.avg)} 步` : '暂无数据';
}

/* ------------------------------------------------------------ 折线抽稀
   LTTB（Largest-Triangle-Three-Buckets）：把 N 个点压到 threshold 个，
   保留每桶里「与前后两点围出三角形面积最大」的那个点 —— 峰谷不会丢，
   视觉曲线与原始数据基本重合，但 Canvas 要描的点少一个数量级。
   一天心率最多 1440 个点，全画等于每次悬停都重走 1440 段贝塞尔。 */
function lttb(pts, threshold) {
  const n = pts.length;
  if (!n || n <= threshold || threshold < 3) return pts;

  const out = new Array(threshold);
  const every = (n - 2) / (threshold - 2);
  let a = 0;
  out[0] = pts[0];

  for (let i = 0; i < threshold - 2; i++) {
    // 下一桶的均值点：当作三角形的第三个顶点
    let avgX = 0, avgY = 0;
    const r0 = Math.floor((i + 1) * every) + 1;
    const r1 = Math.min(Math.floor((i + 2) * every) + 1, n);
    const len = Math.max(1, r1 - r0);
    for (let j = r0; j < r1; j++) { avgX += pts[j].x; avgY += pts[j].y; }
    avgX /= len; avgY /= len;

    // 当前桶里挑面积最大的
    const s0 = Math.floor(i * every) + 1;
    const s1 = Math.min(Math.floor((i + 1) * every) + 1, n - 1);
    const ax = pts[a].x, ay = pts[a].y;
    let best = s0, maxArea = -1;
    for (let j = s0; j < s1; j++) {
      const area = Math.abs((ax - avgX) * (pts[j].y - ay) - (ax - pts[j].x) * (avgY - ay));
      if (area > maxArea) { maxArea = area; best = j; }
    }
    out[i + 1] = pts[best];
    a = best;
  }
  out[threshold - 1] = pts[n - 1];
  return out;
}

/* 折线最多画多少个点 */
const LINE_MAX_POINTS = 300;

/* ------------------------------------------------------------ 渲染：折线 */
function renderLine(id, items, field, color, unit) {
  const host = $(id).parentElement;
  host.querySelectorAll('.empty').forEach((e) => e.remove());
  const pts = (items || []).filter((x) => x[field] != null)
    .map((x) => ({ x: x._t, y: x[field] }));
  if (!pts.length) {
    host.insertAdjacentHTML('beforeend', '<div class="empty">该区间暂无数据</div>');
    mk(id, { type: 'line', data: { datasets: [] } });
    return null;
  }
  /* 统计口径必须用原始点：均值/极值如果按抽稀后的点算会漂 */
  const vals = pts.map((p) => p.y);
  const mn = Math.min(...vals), mx = Math.max(...vals), avg = Math.round(vals.reduce((a, c) => a + c, 0) / vals.length);
  const drawn = lttb(pts, LINE_MAX_POINTS);

  mk(id, {
    type: 'line',
    data: {
      datasets: [{
        data: drawn, borderColor: color, borderWidth: 1.8,
        pointRadius: 0, pointHoverRadius: 3.5, pointHoverBorderWidth: 2,
        pointHoverBackgroundColor: '#fff', pointHoverBorderColor: color,
        fill: true, backgroundColor: grad(id, color, '38'), tension: 0.32,
      }],
    },
    options: {
      responsive: true, maintainAspectRatio: false,
      animation: false, animations: false,
      /* 抽稀后每个点代表一小段时间，index 模式仍是「鼠标最近的那个采样点」 */
      interaction: { mode: 'index', intersect: false },
      parsing: false,          // data 已是 {x,y}，跳过解析直接画
      normalized: true,         // 声明 x 已升序，省掉内部排序
      spanGaps: true,
      plugins: {
        tooltip: {
          callbacks: {
            title: (c) => (c.length ? fmtMDHM(c[0].parsed.x) : ''),
            label: (c) => ` ${Math.round(c.parsed.y * 10) / 10} ${unit}`,
          },
        },
      },
      scales: {
        x: {
          type: 'linear', grid: { display: false }, border: { display: false },
          /* 显式钉住左右端点：不指定 max 时 Chart.js 会把刻度补到下一个整点，
             7 天图就会在 12/5 之后多画出一截空白（看起来像数据缺了）。 */
          min: pts[0].x, max: pts[pts.length - 1].x,
          ticks: {
            color: CSS('--mut'), maxRotation: 0, autoSkipPadding: 24, maxTicksLimit: 6,
            callback: (v) => fmtMD(v),
          },
        },
        y: {
          ...axis().y,
          suggestedMin: Math.floor(mn * 0.96), suggestedMax: Math.ceil(mx * 1.04),
          ticks: { color: CSS('--mut'), maxTicksLimit: 4, padding: 6 },
        },
      },
    },
  });
  return { min: mn, max: mx, avg };
}

/* ------------------------------------------------------------ 渲染：睡眠 */
const STAGE = { 2: ['深睡', '--st-deep'], 3: ['浅睡', '--st-light'], 4: ['REM', '--st-rem'], 5: ['清醒', '--st-awake'] };

function renderSleep(nights) {
  const list = $('sleepList');
  list.innerHTML = '';
  if (!nights || !nights.length) {
    $('stagebar').innerHTML = '';
    list.innerHTML = '<div class="empty">该区间无睡眠记录</div>';
    return;
  }
  // 数组按日期升序；优先取「最近且有分期明细」的那一晚来画时间轴
  const withStages = nights.filter((n) => n.items && n.items.length);
  const last = withStages.length ? withStages[withStages.length - 1] : nights[nights.length - 1];

  // 分期时间轴
  const items = (last.items || []).filter((i) => i.end_time > i.start_time);
  const t0 = Math.min(...items.map((i) => i.start_time));
  const t1 = Math.max(...items.map((i) => i.end_time));
  const total = Math.max(1, t1 - t0);
  $('stagebar').innerHTML = items.map((i) => {
    const pct = ((i.end_time - i.start_time) / total) * 100;
    const meta = STAGE[i.state] || ['未知', '--st-awake'];
    return `<i style="width:${pct.toFixed(2)}%;background:var(${meta[1]})"
      title="${meta[0]} ${fmtHM(i.start_time * 1000)}–${fmtHM(i.end_time * 1000)} · ${Math.round((i.end_time - i.start_time) / 60)} 分"></i>`;
  }).join('');

  $('lgDeep').textContent = hm(last.sleep_deep_duration);
  $('lgLight').textContent = hm(last.sleep_light_duration);
  $('lgRem').textContent = hm(last.sleep_rem_duration);
  $('lgAwake').textContent = hm(last.sleep_awake_duration);
  $('lgScore').textContent = last.sleep_score ?? '—';
  $('tagSleep').textContent =
    `${fmtMD(last.bedtime * 1000)} ${fmtHM(last.bedtime * 1000)} → ${fmtHM(last.device_wake_up_time * 1000)} · ${durMin(last.sleep_total_duration)}`;
  $('tagSleepN').textContent = `睡眠 ${nights.length} 晚`;

  // 近 N 晚列表
  list.innerHTML = nights.map((s) => {
    const seg = [
      [s.sleep_deep_duration || 0, '--st-deep'],
      [s.sleep_light_duration || 0, '--st-light'],
      [s.sleep_rem_duration || 0, '--st-rem'],
      [s.sleep_awake_duration || 0, '--st-awake'],
    ];
    const sum = seg.reduce((a, c) => a + c[0], 0);
    // 官方某些夜晚只给了总时长、没有分期明细，用一条灰色占位避免进度条塌成一条细线
    const bar = sum > 0
      ? seg.map(([m, c]) => `<i style="width:${((m / sum) * 100).toFixed(1)}%;background:var(${c})"></i>`).join('')
      : `<i style="width:100%;background:var(--bd)" title="该晚官方未提供分期明细"></i>`;
    const deepTxt = sum > 0 ? `深睡 ${hm(s.sleep_deep_duration)}` : '未分期';
    return `<div class="sleeprow">
      <div class="date">${fmtMD(s.bedtime * 1000)}</div>
      <div class="bar" title="深睡 ${hm(s.sleep_deep_duration)} / 浅睡 ${hm(s.sleep_light_duration)} / REM ${hm(s.sleep_rem_duration)}">${bar}</div>
      <div class="meta num">${hm(s.sleep_total_duration)} · ${deepTxt}</div>
    </div>`;
  }).join('');
}

/* ------------------------------------------------------------ 渲染：运动 */
/* 表格随主页面自然流式展开，默认只画最近 15 条，避免几百行把页面撑爆。 */
const SPORT_PAGE = 15;
let sportAll = [];
let sportShown = SPORT_PAGE;

function renderSport(items) {
  sportAll = items || [];
  sportShown = SPORT_PAGE;
  $('tagSportN').textContent = `运动 ${sportAll.length} 次`;
  paintSportRows();
}

function paintSportRows() {
  const tb = $('tSport').querySelector('tbody');
  if (!sportAll.length) {
    tb.innerHTML = '<tr><td colspan="8" class="empty">该区间无运动记录</td></tr>';
    $('sportMore').hidden = true;
    return;
  }
  tb.innerHTML = sportAll.slice(0, sportShown).map((s) => {
    const dist = s.distance ? km(s.distance) : '—';
    return `<tr>
      <td class="num">${fmtRecTime(s.start_time || s._t)}</td>
      <td><span class="badge ${esc(sportBadge(s._key))}"><img class="sico" src="./assets/icons/${sportIcon(s._key)}" alt=""/>${esc(sportName(s._key))}</span></td>
      <td class="num">${dur(s.duration)}</td>
      <td class="num">${dist}</td>
      <td class="num">${pace(s.avg_pace)}</td>
      <td class="num">${num(s.calories)}</td>
      <td class="num">${s.avg_hrm ?? '—'}</td>
      <td class="num">${s.train_effect ?? '—'}</td>
    </tr>`;
  }).join('');
  const box = $('sportMore');
  box.hidden = sportAll.length <= SPORT_PAGE;
  if (!box.hidden) {
    const rest = sportAll.length - sportShown;
    box.innerHTML = `<button class="mini" type="button">${rest > 0 ? `展开更多（还有 ${rest} 条）` : '收起'}</button>`;
  }
}

/* ==========================================================================
   历史数据日历（复刻历史数据选择器）
   - 数据源：/api/calendar/dates → { "YYYY-MM-DD": {steps, sleep_min, has_workout} }
   - 有数据的日期：数字下方 4px 实心点；无数据：下方留空、数字变浅、不可点击
   - 选中日期：实心圆底反白
   ========================================================================== */

const CAL = {
  data: null,        // 日期字典，O(1) 查表
  min: null,
  max: null,
  months: [],        // ['2019-03', ..., '2026-12']，升序
  view: 'day',       // day | week | month
  open: false,
  ready: false,
  cursor: null,      // 快捷跳转栏当前停留的月份 'YYYY-MM'
  jumping: null,     // 正在跳转的目标月，用于屏蔽滚动反推
  offsets: [],       // [{ym, top}] 每个月份块在滚动内容里的绝对位置
  years: [],         // ['2020', ..., '2026']
  year: null,        // 当前渲染的年份（只画这一年的 12 个月）
};

const WD = ['日', '一', '二', '三', '四', '五', '六'];
const ymd = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const parseYMD = (s) => { const [y, m, d] = s.split('-').map(Number); return new Date(y, m - 1, d); };
const fmtMD2 = (s) => { const d = parseYMD(s); return `${d.getMonth() + 1}/${d.getDate()}`; };

/* a、b 为 'YYYY-MM'，返回其间所有月份（含端点） */
function monthsBetween(a, b) {
  const out = [];
  if (!a || !b) return out;
  let y = +a.slice(0, 4), m = +a.slice(5, 7);
  const ey = +b.slice(0, 4), em = +b.slice(5, 7);
  while (y < ey || (y === ey && m <= em)) {
    out.push(`${y}-${pad(m)}`);
    if (++m > 12) { m = 1; y++; }
  }
  return out;
}

/* 某个日期所在的「周一 ~ 周日」边界 */
function weekBounds(ds) {
  const d = parseYMD(ds);
  const back = (d.getDay() + 6) % 7;
  const s = new Date(d); s.setDate(d.getDate() - back);
  const e = new Date(s); e.setDate(s.getDate() + 6);
  return [ymd(s), ymd(e)];
}

function monthDays(ym) {
  const [y, m] = ym.split('-').map(Number);
  return new Date(y, m, 0).getDate();
}

/* --------------------------------------------------- 单月网格 */
function calMonthHTML(ym) {
  const [y, m] = ym.split('-').map(Number);
  const lead = (new Date(y, m - 1, 1).getDay() + 6) % 7;   // 周一为第一列
  const dim = monthDays(ym);
  const total = Math.ceil((lead + dim) / 7) * 7;
  const sel = STATE.date;
  const curM = !!sel && sel.slice(0, 7) === ym;

  let ws = '', we = '';
  if (CAL.view === 'week' && sel) [ws, we] = weekBounds(sel);

  const out = [
    `<section class="cal-m${curM ? ' cur' : ''}" data-ym="${ym}">`,
    `<h4>${y}年${m}月</h4><div class="cal-g">`,
  ];

  for (let i = 0; i < total; i++) {
    const dt = new Date(y, m - 1, 1 - lead + i);
    const ds = ymd(dt);
    const col = i % 7;
    const band = !!ws && ds >= ws && ds <= we;
    const bc = (band && col === 0 ? ' wks' : '') + (band && col === 6 ? ' wke' : '');

    if (dt.getMonth() !== m - 1) {          // 上下月补白
      out.push(`<span class="cal-pad${band ? ' inweek' + bc : ''}"></span>`);
      continue;
    }

    const info = CAL.data[ds];
    const has = !!info;
    const cls = ['cal-d'];
    if (has) cls.push('has');
    if (!has && CAL.max && ds > CAL.max) cls.push('out');
    if (ds === sel) cls.push('sel');
    if (band) { cls.push('inweek'); if (col === 0) cls.push('wks'); if (col === 6) cls.push('wke'); }

    out.push(
      `<button class="${cls.join(' ')}" data-date="${ds}"${has ? '' : ' disabled'}` +
      `${ds === sel ? ' aria-current="date"' : ''} title="${ds}${has ? ` · ${num(info.steps)} 步` : ' · 无数据'}">` +
      `<span class="n">${dt.getDate()}</span><i class="dot"></i></button>`
    );
  }
  out.push('</div></section>');
  return out.join('');
}

/* 某个年份下实际有数据的月份（升序） */
function calMonthsOf(y) {
  const ys = String(y);
  return CAL.months.filter((m) => m.slice(0, 4) === ys);
}

/* 只渲染当前选中年份的 12 个月。
   一次性铺满 2020~2026 是 79 个月、约 3,500 个按钮节点，弹窗一开就要做一次
   全量样式重排；按年渲染后每次只有 ~400 个节点，切换年份再重建。 */
function calRender() {
  const scroll = $('calScroll');
  const keep = scroll.scrollTop;
  const parts = ['<div class="calwd">' + ['一', '二', '三', '四', '五', '六', '日'].map((x) => `<span>${x}</span>`).join('') + '</div>'];
  const list = calMonthsOf(CAL.year);
  for (const ym of list) parts.push(calMonthHTML(ym));
  scroll.innerHTML = parts.join('');
  calOffsets();                     // innerHTML 会把 scrollTop 归零，此时量位置最准
  scroll.scrollTop = keep;
}

/* 切换渲染年份：只重建这一年的 12 个月 */
function calSetYear(year) {
  const y = String(year);
  if (!CAL.years.includes(y)) return false;
  if (CAL.year === y) return true;
  CAL.year = y;
  calRender();
  const ys = $('calYear');
  if (ys && ys.value !== y) ys.value = y;
  return true;
}

/* 缓存每个月份块的位置，滚动时二分查找，避免每帧 93 次 getBoundingClientRect */
function calOffsets() {
  const scroll = $('calScroll');
  const base = scroll.getBoundingClientRect().top;
  CAL.offsets = Array.from(scroll.querySelectorAll('.cal-m')).map((sec) => ({
    ym: sec.dataset.ym,
    top: sec.getBoundingClientRect().top - base + scroll.scrollTop,
  }));
}

/* --------------------------------------------------- 年月快捷跳转 */
function calNavBounds() {
  return { first: CAL.months[0] || '', last: CAL.months[CAL.months.length - 1] || '' };
}

function calSetBar(ym) {
  const y = ym.slice(0, 4), m = +ym.slice(5, 7);
  const ys = $('calYear'), ms = $('calMonth');
  if (ys && ys.value !== y) ys.value = y;
  if (ms && ms.value !== String(m)) ms.value = String(m);

  const { first, last } = calNavBounds();
  const prev = $('calPrev'), next = $('calNext');
  if (prev) prev.disabled = !first || ym <= first;
  if (next) next.disabled = !last || ym >= last;
}

/* 把某个月滚到可视区顶部（表头下方） */
/* 表头高度：月份块要停在吸顶表头下方 */
function calPad() {
  const wd = $('calScroll').querySelector('.calwd');
  return (wd ? wd.offsetHeight : 30) + 6;
}

function calJumpTo(ym) {
  if (!ym || !CAL.months.includes(ym)) return;
  // 目标月不在当前渲染年份里：先只重建那一年的 12 个月
  if (ym.slice(0, 4) !== CAL.year) calSetYear(ym.slice(0, 4));
  const sc = $('calScroll');
  calOffsets();                      // 每次现量，避免字体/主题变化后缓存失真
  const off = CAL.offsets.find((o) => o.ym === ym);
  if (!off) return;

  CAL.cursor = ym;
  CAL.jumping = ym;                // 动画期间别让滚动同步把 cursor 改成中途经过的月份
  calUserScrolled = true;          // 别让开合时的自动对齐把位置抢回去
  calSetBar(ym);

  const want = Math.max(0, off.top - calPad());
  // 跨好几年时平滑滚动要滑过几十个月，纯属折磨；近距离才用动画
  const far = Math.abs(want - sc.scrollTop) > sc.clientHeight * 2;
  sc.scrollTo({ top: want, behavior: far ? 'auto' : 'smooth' });

  /* MiSans 是可变字体，字体就绪后行高变化会让位置漂几个字；
     落位后再校一次，只在仍停在目标月时生效。 */
  const settle = () => {
    if (!CAL.open || CAL.jumping !== ym) return;
    calOffsets();
    const o2 = CAL.offsets.find((o) => o.ym === ym);
    if (!o2) return;
    const w = Math.max(0, o2.top - calPad());
    if (Math.abs(sc.scrollTop - w) > 3) sc.scrollTop = w;
  };
  setTimeout(settle, 140);
  setTimeout(settle, 620);
  setTimeout(() => { if (CAL.jumping === ym) CAL.jumping = null; }, 700);
}

function calStep(delta) {
  const cur = CAL.cursor || (STATE.date || CAL.max || '').slice(0, 7);
  let y = +cur.slice(0, 4), m = +cur.slice(5, 7) + delta;
  if (m < 1) { m = 12; y -= 1; }
  if (m > 12) { m = 1; y += 1; }
  const ym = `${y}-${pad(m)}`;
  if (!CAL.months.includes(ym)) return;
  calJumpTo(ym);
}

/* 年份/月份下拉变动 → 就近落到有数据的月份 */
function calPickYM(y, m) {
  const want = `${y}-${pad(m)}`;
  const list = calMonthsOf(y);
  if (list.length) {
    calSetYear(y);                             // 先切年份，再落到目标月
    return calJumpTo(list.includes(want) ? want : (m === 12 ? list[list.length - 1] : list[0]));
  }
  const { first, last } = calNavBounds();
  if (want <= first) return calJumpTo(first);
  if (want >= last) return calJumpTo(last);
  return calJumpTo(CAL.months[CAL.months.length - 1]);
}

/* 手动滚动时，反推当前停在哪个年月，保持下拉框同步 */
function calSyncFromScroll() {
  if (CAL.jumping) return;           // 跳转动画途中不反推，否则下拉框会乱跳
  const sc = $('calScroll');
  const arr = CAL.offsets;
  if (!arr.length) return;
  const y = sc.scrollTop + 46;
  let lo = 0, hi = arr.length - 1, hit = arr[0].ym;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (arr[mid].top <= y) { hit = arr[mid].ym; lo = mid + 1; } else hi = mid - 1;
  }
  /* 滚到底部时最后一个月顶不到视口顶，按上面的规则会报成上一个月；
     如果选中日期的月份明确在视野上半区，以它为准。 */
  const selYm = (STATE.date || '').slice(0, 7);
  const sel = arr.find((o) => o.ym === selYm);
  if (sel && sel.top >= sc.scrollTop - 8 && sel.top <= sc.scrollTop + sc.clientHeight * 0.6) hit = selYm;

  if (hit !== CAL.cursor) { CAL.cursor = hit; calSetBar(hit); }
}

/* --------------------------------------------------- 汇总条 */
function calPeriod() {
  const d = STATE.date || CAL.max;
  if (CAL.view === 'day') return { from: d, to: d, total: 1 };
  if (CAL.view === 'week') { const [f, t] = weekBounds(d); return { from: f, to: t, total: 7 }; }
  const ym = d.slice(0, 7);
  return { from: `${ym}-01`, to: `${ym}-${pad(monthDays(ym))}`, total: monthDays(ym) };
}

function calSummary() {
  const d = STATE.date || CAL.max;
  if (!d || !CAL.data) { $('calSum').innerHTML = ''; return; }

  const { from, to, total } = calPeriod();
  let steps = 0, sleepSum = 0, sleepDays = 0, days = 0;

  for (const ds in CAL.data) {
    if (ds < from || ds > to) continue;
    const info = CAL.data[ds];
    steps += info.steps || 0;
    if (info.sleep_min) { sleepSum += info.sleep_min; sleepDays++; }
    days++;
  }

  const isDay = CAL.view === 'day';
  const dt = parseYMD(d);
  const per = isDay
    ? `<b>${dt.getFullYear()} 年 ${dt.getMonth() + 1} 月 ${dt.getDate()} 日</b> 周${WD[dt.getDay()]}`
    : CAL.view === 'week'
      ? `<b>${fmtMD2(from)} – ${fmtMD2(to)}</b> 该周`
      : `<b>${d.slice(0, 4)} 年 ${+d.slice(5, 7)} 月</b> 整月`;

  const sleepTxt = sleepDays ? hm(sleepSum / sleepDays) : '—';

  $('calSum').innerHTML =
    `<div class="per">${per}<span style="margin-left:auto">${days} 天有记录</span></div>
     <div class="rows">
       <div class="s"><div class="k">${isDay ? '步数' : '总步数'}</div>
         <div class="v num">${num(steps)}<span class="u">步</span></div></div>
       <div class="s"><div class="k">${isDay ? '睡眠' : '日均睡眠'}</div>
         <div class="v num">${sleepTxt}<span class="u${sleepDays ? '' : ' none'}">${isDay ? '时长' : '日均'}</span></div></div>
       <div class="s"><div class="k">记录</div>
         <div class="v num">${days}<span class="u">/ ${total} 天</span></div></div>
     </div>`;
}

/* --------------------------------------------------- 开合与选中 */
let calUserScrolled = false;   // 用户手动滚过就不再自动对齐

function calScrollToSelected() {
  const sc = $('calScroll');
  const ym = (STATE.date || CAL.max || '').slice(0, 7);
  calOffsets();                      // 量最新位置：字体加载后行高会变，缓存会旧
  const off = CAL.offsets.find((o) => o.ym === ym);
  if (!off) return;
  sc.scrollTop = Math.max(0, off.top - calPad());
}

function calPaintSelection() {
  const scroll = $('calScroll');
  scroll.querySelectorAll('.cal-d.sel').forEach((e) => { e.classList.remove('sel'); e.removeAttribute('aria-current'); });
  const el = scroll.querySelector(`.cal-d[data-date="${STATE.date}"]`);
  if (el) { el.classList.add('sel'); el.setAttribute('aria-current', 'date'); }

  const ym = (STATE.date || '').slice(0, 7);
  scroll.querySelectorAll('.cal-m.cur').forEach((e) => e.classList.remove('cur'));
  const sec = scroll.querySelector(`.cal-m[data-ym="${ym}"]`);
  if (sec) sec.classList.add('cur');
}

function calOpen() {
  if (!CAL.ready || CAL.open) return;
  lockBodyScroll(true);
  $('calFold').hidden = false;
  void $('calFold').offsetWidth;
  $('calFold').classList.add('open');
  $('btnCal').setAttribute('aria-expanded', 'true');
  CAL.open = true;
  calUserScrolled = false;
  /* 打开时永远先落到选中日期所在年，避免「明明选中 2021 却渲染 2026」 */
  const openYm = (STATE.date || CAL.max || '').slice(0, 4);
  if (openYm && openYm !== CAL.year && CAL.years.includes(openYm)) CAL.year = openYm;
  calRender();
  calSummary();
  calScrollToSelected();
  CAL.cursor = (STATE.date || CAL.max || '').slice(0, 7);
  calSetBar(CAL.cursor);

  /* MiSans 是可变字体，加载完成后行高会变，需再对齐一次 */
  const realign = () => {
    if (CAL.open && !calUserScrolled) { calScrollToSelected(); calSyncFromScroll(); }
  };
  requestAnimationFrame(realign);
  setTimeout(realign, 100);
  setTimeout(realign, 400);
  if (document.fonts && document.fonts.ready) document.fonts.ready.then(realign).catch(() => {});

  const sc = $('calScroll');
  const stop = () => { calUserScrolled = true; };
  sc.addEventListener('wheel', stop, { once: true, passive: true });
  sc.addEventListener('pointerdown', stop, { once: true, passive: true });
}

function calClose() {
  if (!CAL.open) return;
  CAL.open = false;
  lockBodyScroll(false);
  $('calFold').classList.remove('open');
  $('calFold').hidden = true;
  $('btnCal').setAttribute('aria-expanded', 'false');
}

function calToggle() { CAL.open ? calClose() : calOpen(); }

function setCalView(v) {
  if (!['day', 'week', 'month'].includes(v) || v === CAL.view) return;
  CAL.view = v;
  Array.from($('calTabs').children).forEach((x) => x.classList.toggle('on', x.dataset.view === v));
  calRender();
  calSummary();
}

/* 选中某一天 → 主看板换日 + 收起日历 */
function pickDate(ds) { return goToDate(ds, { from: 'calendar' }); }

/* ==========================================================================
   唯一的「当前日期」入口：下拉框 / 日历 / 柱状图点击 / 「今」按钮 全走这里。
   标题同步更新在前（不等网络），数据渲染在后，避免出现「标题变了数据没变」。
   ========================================================================== */
function renderDateHeader(ds) {
  const d = parseYMD(ds);
  STATE.year = d.getFullYear();
  $('heroDate').textContent = `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日`;
  $('heroWeek').textContent = WEEK[d.getDay()];
}

function syncUrlDate(ds) {
  try {
    const u = new URL(location.href);
    u.searchParams.set('date', ds);
    history.replaceState(null, '', u);
  } catch (e) { /* file:// 或受限环境忽略 */ }
}

function goToDate(ds, opt = {}) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(ds || '')) return false;
  const known = (CAL.data && CAL.data[ds]) || STATE.dates.includes(ds);
  if (!known) { toast(`<b>${ds}</b> 没有记录，换个日期看看`); return false; }

  STATE.date = ds;

  /* 下拉框：没有这一项就按日期顺序插进去 */
  const sel = $('date');
  if (!Array.from(sel.options).some((o) => o.value === ds)) {
    const op = document.createElement('option');
    op.value = ds;
    op.textContent = ds;
    const next = Array.from(sel.options).find((o) => o.value < ds);
    sel.insertBefore(op, next || null);
  }
  sel.value = ds;

  renderDateHeader(ds);
  syncUrlDate(ds);
  calClose();                       // 不论从哪儿点进来，都收起日历

  if (CAL.ready) calPaintSelection();
  /* 详情页打开时换日：留在详情页刷新同指标，别把人踢回看板 */
  if (typeof DETAIL !== 'undefined' && DETAIL.open) return loadDetail();
  return loadAll();
}

async function initCalendar() {
  const c = await api('/api/calendar/dates');
  CAL.data = c.dates || {};
  CAL.min = c.min_date;
  CAL.max = c.max_date;
  CAL.months = monthsBetween((CAL.min || '').slice(0, 7), (CAL.max || '').slice(0, 7));
  CAL.years = [...new Set(CAL.months.map((x) => x.slice(0, 4)))];
  /* 默认只渲染「当前选中日期所在年」，没有则退回最新一年 */
  CAL.year = ((STATE.date || CAL.max || '').slice(0, 4)) || CAL.years[CAL.years.length - 1] || null;
  if (!CAL.years.includes(CAL.year)) CAL.year = CAL.years[CAL.years.length - 1] || null;
  CAL.ready = true;

  $('calFoot').innerHTML =
    `<span>${CAL.min} ~ ${CAL.max}</span><span>${num(c.total_dates)} 天有记录</span>`;

  /* 年份 / 月份快选器：把 7 年跨度压成两次点击 */
  $('calYear').innerHTML = CAL.years.map((y) => `<option value="${y}">${y}年</option>`).join('');
  if (CAL.year) $('calYear').value = CAL.year;
  $('calMonth').innerHTML = Array.from({ length: 12 }, (_, i) => `<option value="${i + 1}">${i + 1}月</option>`).join('');
  if (window.CSelect) {
    window.CSelect.enhance($('calYear'));
    window.CSelect.enhance($('calMonth'));
  }

  $('calYear').onchange = (e) => calPickYM(+e.target.value, +$('calMonth').value);
  $('calMonth').onchange = (e) => calPickYM(+$('calYear').value, +e.target.value);
  $('calPrev').onclick = () => calStep(-1);
  $('calNext').onclick = () => calStep(1);
  $('btnCal').onclick = calToggle;
  $('btnCalClose').onclick = calClose;
  $('btnCalToday').onclick = goLatest;
  $('btnToday').onclick = goLatest;

  /* 以下监听只在首次绑定，同步完成后重算索引时不能重复注册 */
  if (CAL.bound) return;
  CAL.bound = true;

  /* 滚动时反向同步下拉框（节流到一帧一次） */
  let raf = 0;
  $('calScroll').addEventListener('scroll', () => {
    if (raf) return;
    raf = requestAnimationFrame(() => { raf = 0; calSyncFromScroll(); });
  }, { passive: true });

  $('calFold').addEventListener('mousedown', (e) => {
    if (!e.target.closest('.calpanel')) calClose();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && CAL.open) calClose();
  });

  $('calTabs').addEventListener('click', (e) => {
    const b = e.target.closest('button[data-view]');
    if (b) setCalView(b.dataset.view);
  });

  $('calScroll').addEventListener('click', (e) => {
    const b = e.target.closest('.cal-d.has');
    if (b) pickDate(b.dataset.date);
  });
}

function goLatest() {
  return goToDate(STATE.defaultDate || CAL.max, { from: 'today' });
}

/* ------------------------------------------------------------ 主流程 */
let loadSeq = 0;      // 连点两下时，只认最后一次请求的结果

async function loadAll() {
  const seq = ++loadSeq;
  const date = STATE.date, hours = STATE.hours;
  const days = Math.max(7, Math.ceil(hours / 24));

  hideTip();                        // 换日后旧的悬停气泡必须收掉

  /* 标题先走，不等网络 */
  if (date) renderDateHeader(date);

  let ov, hr, spo2, stress, sleep, steps, goals, sport, week;
  try {
    [ov, hr, spo2, stress, sleep, steps, goals, sport] = await Promise.all([
      api(`/api/overview?${qs({ date })}`),
      api(`/api/series/heart_rate?${qs({ date, hours })}`),
      api(`/api/series/spo2?${qs({ date, hours })}`),
      api(`/api/series/stress?${qs({ date, hours })}`),
      api(`/api/series/sleep?${qs({ date, n: 7 })}`),
      api(`/api/series/steps?${qs({ date, days })}`),
      api(`/api/daily_goals?${qs({ date })}`),
      api(`/api/sport_records?${qs({ date, days: 3650, type: $('sportType').value })}`),
    ]);
    if (seq !== loadSeq) return;
    // 近 14 天对比单独取，避免与当前范围耦合
    week = await api(`/api/series/steps?${qs({ date, days: 14 })}`);
  } catch (e) {
    if (seq !== loadSeq) return;
    $('txtSrc').textContent = '后端未连接';
    $('dotSrc').className = 'dot err';
    toast(`数据加载失败：${esc(e.message)}<br/>本地数据服务没有响应，稍等片刻再试`);
    return;
  }
  if (seq !== loadSeq) return;      // 期间又切了日期，丢弃这批

  $('dotSrc').className = 'dot';
  $('txtUpd').textContent = '查询 ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
  $('tagVital').textContent = `采样 ${num(ov.vital_count)} 条`;

  renderRings(ov, goals.items || []);
  renderCards(ov, { hr: hr.items || [], spo2: spo2.items || [], steps: steps.items || [] });
  renderSteps(steps.items || []);
  renderWeek((week && week.items) || []);

  const h = renderLine('cHr', hr.items, 'bpm', C.hr, 'bpm');
  const s = renderLine('cSpo2', spo2.items, 'spo2', C.spo2, '%');
  const st = renderLine('cStress', stress.items, 'stress', C.cal, '');

  $('tagHr').textContent = h
    ? `均值 ${Math.round(h.avg)} · ${Math.round(h.min)}~${Math.round(h.max)} bpm`
    : '无数据';
  $('tagSpo2').textContent = s
    ? `均值 ${Math.round(s.avg * 10) / 10}% · 最低 ${Math.round(s.min)}%`
    : '无数据';
  $('tagStress').textContent = st
    ? `均值 ${Math.round(st.avg)} · 峰值 ${Math.round(st.max)}`
    : '无数据';

  renderSleep(sleep.items || []);
  renderSport(sport.items || []);

  /* 库里有一部分日期只有睡眠或运动记录，点开就是大片空白，
     不解释一句容易被当成「又没反应」 */
  if (STATE.rows > 0 && !ov.vital_count && !ov.steps_today) {
    toast(`<b>${esc(date)}</b> 只有睡眠 / 运动记录，没有步数与体征采样`);
  }
}

/* ------------------------------------------------------------ 初始化 */
async function init() {
  /* 骨架 */
  $('rings').innerHTML = [1, 2, 3, 4].map(() => `<div class="ring">
    <div class="skl" style="width:76px;height:76px;border-radius:50%"></div>
    <div style="flex:1"><div class="skl" style="height:11px;width:52%"></div>
    <div class="skl" style="height:19px;width:78%;margin-top:8px"></div></div></div>`).join('');
  $('cards').innerHTML = [1, 2, 3, 4].map(() => `<div class="card">
    <div class="skl" style="height:11px;width:46%"></div>
    <div class="skl" style="height:23px;width:62%;margin-top:10px"></div></div>`).join('');

  let health;
  try {
    health = await api('/api/health');
  } catch (e) {
    $('txtSrc').textContent = '后端未连接';
    $('dotSrc').className = 'dot err';
    return;
  }

  $('dotSrc').className = 'dot';
  $('txtSrc').textContent = `本地数据 · ${num(health.rows)} 条`;
  $('footSrc').textContent =
    `本机健康数据 · 日汇总 ${num(health.counts.daily_summary)} 行 / 采样 ${num(health.counts.vital_samples)} 行 / ` +
    `睡眠 ${num(health.counts.sleep_stages)} 行 / 运动 ${num(health.counts.workout_records)} 行`;
  $('footRows').textContent = `最新采样 ${health.latest_vital_date} · 最新日汇总 ${health.latest_daily_date}`;

  /* 日期下拉：只列出有采样数据的日期，保证选中即非空白 */
  STATE.dates = health.dates;
  STATE.date = health.default_date;
  STATE.defaultDate = health.default_date;
  STATE.rows = health.rows || 0;

  /* 深链接：?date=2024-03-15 直接定位到某天 */
  const qd = new URLSearchParams(location.search).get('date');
  if (qd && isValidYMD(qd)) {
    STATE.date = qd;
    if (!STATE.dates.includes(qd)) STATE.dates = [qd, ...STATE.dates];
  }
  $('date').innerHTML = STATE.dates.map((x) => `<option value="${esc(x)}"${x === STATE.date ? ' selected' : ''}>${esc(x)}</option>`).join('');

  /* 原生 <select> 全部换成自定义圆角浮层（保留 value / change 语义） */
  const CS = window.CSelect;
  if (CS) {
    CS.enhance($('date'));
    CS.enhance($('range'));
    CS.enhance($('sportType'), { cls: 'csinline' });
  }

  /* 历史数据日历索引（失败不影响主看板） */
  try {
    await initCalendar();
  } catch (e) {
    console.warn('日历索引加载失败', e);
    $('btnCal').disabled = true;
    $('btnToday').disabled = true;
  }

  bindDetailUI();

  /* 事件：所有换日入口统一走 goToDate，保证下拉框 / 标题 / 图表 / 日历选中项永远一致 */
  /* 标题先落地再去取数据：换日时左上角那行「YYYY 年 M 月 D 日」不允许慢半拍 */
  $('date').onchange = (e) => {
    const ds = e.target.value;
    if (/^\d{4}-\d{2}-\d{2}$/.test(ds)) renderDateHeader(ds);
    goToDate(ds, { from: 'select' });
  };
  $('range').onchange = (e) => { STATE.hours = +e.target.value; loadAll(); };
  $('sportType').onchange = () => loadAll();
  $('sportMore').onclick = () => {
    sportShown = sportShown >= sportAll.length ? SPORT_PAGE : sportShown + SPORT_PAGE;
    paintSportRows();
  };
  $('btnTheme').onclick = () => {
    applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark');
    Chart.defaults.color = CSS('--mut');
    Object.keys(charts).forEach((id) => {
      try { charts[id].destroy(); } catch (e) { /* 忽略 */ }
      delete charts[id];
    });
    loadAll();
    if (DETAIL.open && DETAIL.data) renderDetailChart(DETAIL.data);
  };

  /* 运动类型下拉 */
  try {
    const t = await api('/api/sport_types');
    const sel = $('sportType');
    for (const x of (t.types || [])) {
      const o = document.createElement('option');
      o.value = x.key;
      o.textContent = `${sportName(x.key)} (${x.count})`;
      sel.appendChild(o);
    }
  } catch (e) { /* 忽略 */ }

  await loadAll();

  /* 深链接：?cal=1 直接展开日历，可配 &view=week|month 与 &date=YYYY-MM-DD */
  const qp = new URLSearchParams(location.search);
  if (qp.get('cal') === '1') {
    setCalView(qp.get('view') || 'day');
    calOpen();
  }
}

init().catch((e) => {
  console.error(e);
  $('txtSrc').textContent = '加载失败：' + e.message;
  $('dotSrc').className = 'dot err';
});

/* ------------------------------------------------------------ 桌面壳层桥接
   登录弹窗同步完成后要能刷新看板；壳层不直接碰模块内部函数。 */

/* 后台同步完成：重取元信息（日期列表可能变长）→ 重建日历索引 → 跳到最新一天。
   不用整页 reload，省掉重解析字体和图表的一两秒。 */
async function refreshAfterSync() {
  let h;
  try {
    h = await api('/api/health');
  } catch (e) {
    return loadAll();
  }
  STATE.dates = (h.dates || []).slice();
  STATE.defaultDate = h.default_date;
  STATE.rows = h.rows || 0;
  $('txtSrc').textContent = `本地数据 · ${num(h.rows)} 条`;
  $('footRows').textContent = `最新采样 ${h.latest_vital_date} · 最新日汇总 ${h.latest_daily_date}`;

  const sel = $('date');
  const keep = STATE.date;
  sel.innerHTML = STATE.dates.map((x) => `<option value="${esc(x)}"${x === keep ? ' selected' : ''}>${esc(x)}</option>`).join('');
  if (window.CSelect) window.CSelect.refresh(sel);

  try { await initCalendar(); } catch (e) { /* 日历失败不影响主表 */ }

  const target = h.default_date || keep;
  if (target && target !== keep) return goToDate(target, { from: 'sync' });
  return loadAll();
}

/* 窗口缩放：Chart.js 那条线由 defaults.resizeDelay = 150 合并；
   这里补一条同样 150ms 防抖的「日历位置重算」。拖拽窗口时不必每帧去量
   12 个月块的位置，松手后再算一次就够。 */
let __rzTimer = 0;
window.addEventListener('resize', () => {
  if (__rzTimer) return;
  __rzTimer = setTimeout(() => {
    __rzTimer = 0;
    if (CAL.open) { calOffsets(); calScrollToSelected(); }
  }, 150);
}, { passive: true });

window.__dash = {
  reload: () => loadAll(),
  latest: () => goLatest(),
  refreshAll: () => refreshAfterSync(),
  openDetail,
  closeDetail,
  isDetailOpen: () => DETAIL.open,
  toast,
};

/* ==========================================================================
   指标详情页（首页卡片下钻）
   --------------------------------------------------------------------------
   同一个 <canvas> 承载两种形态：连续折线面积图 / Min-Max 区间柱。
   Chart.js 不带 DataZoom，滚轮缩放与拖拽平移自己实现：只改
   scales.x.min/max 再 update('none')，跳掉过渡动画，拖一下重画几百个点也不卡。
   ========================================================================== */

const METRIC_META = {
  steps: { label: '步数', icon: 'metric_step.webp', color: C.step, unit: '步' },
  calories: { label: '活动热量', icon: 'metric_calorie.webp', color: C.cal, unit: 'kcal' },
  distance: { label: '距离', icon: 'metric_distance.webp', color: C.spo2, unit: 'km' },
  floors: { label: '楼层', icon: 'metric_floors.webp', color: C.sleep, unit: '层' },
  rest_hr: { label: '静息心率', icon: 'metric_heart.webp', color: C.hr, unit: 'bpm' },
  heart_rate: { label: '心率', icon: 'metric_heart.webp', color: C.hr, unit: 'bpm' },
  spo2: { label: '血氧饱和度', icon: 'metric_spo2.webp', color: C.spo2, unit: '%' },
  stress: { label: '压力', icon: 'metric_stress.webp', color: C.cal, unit: '' },
  sleep: { label: '睡眠', icon: 'metric_sleep.webp', color: C.sleep, unit: 'min' },
};

/* 叠加对比：只列真能同时取到的指标，避免选了之后空一片 */
const COMPARE_OPTS = {
  heart_rate: [['', '不叠加'], ['steps', '叠加步数'], ['calories', '叠加热量'], ['spo2', '叠加血氧']],
  spo2: [['', '不叠加'], ['heart_rate', '叠加心率']],
  stress: [['', '不叠加'], ['heart_rate', '叠加心率']],
  steps: [['', '不叠加'], ['calories', '叠加活动热量'], ['rest_hr', '叠加静息心率']],
  calories: [['', '不叠加'], ['steps', '叠加步数'], ['rest_hr', '叠加静息心率']],
  rest_hr: [['', '不叠加'], ['heart_rate', '叠加全天心率']],
  sleep: [['', '不叠加'], ['heart_rate', '叠加夜间心率'], ['spo2', '叠加夜间血氧']],
};

const DETAIL = {
  open: false, metric: null, grain: 'day', mode: 'line', compare: '',
  data: null, zoom: null, full: null, seq: 0, rawOpen: false, rawAbn: false,
};

const SL_LABEL = { 2: '深睡', 3: '浅睡', 4: 'REM', 5: '清醒' };

function detailMeta(k) {
  return METRIC_META[k] || { label: k, icon: 'metric_heart.webp', color: C.hr, unit: '' };
}

function fmtStamp(ms, grain, span) {
  const d = new Date(ms);
  if (grain === 'year') return `${d.getFullYear()}/${pad(d.getMonth() + 1)}`;
  // 月粒度跨年时「11/1」会重复出现两次，带上年份才分得清是哪一年
  if (grain === 'month') {
    if (span && span > 330 * 86400000) return `${d.getFullYear()}/${pad(d.getMonth() + 1)}`;
    return `${d.getMonth() + 1}/${d.getDate()}`;
  }
  if (grain === 'week') return `${d.getMonth() + 1}/${d.getDate()}`;
  // 日粒度有两种数据：单日的高频采样看时刻，
  // 日汇总（静息心率、步数趋势）跨 30 天，刻度必须出日期，否则一串时刻看着像时间倒流
  if (span && span > 36 * 3600 * 1000) return `${d.getMonth() + 1}/${d.getDate()}`;
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function valTxt(v, unit) {
  if (v == null || !isFinite(v)) return '—';
  const n = Math.abs(v) >= 100 ? Math.round(v) : Math.round(v * 10) / 10;
  return unit ? `${n} ${unit}` : `${n}`;
}

/* ------------------------------------------------------------ 详情：数据 */
async function loadDetail() {
  const seq = ++DETAIL.seq;
  const q = qs({ metric: DETAIL.metric, date: STATE.date, grain: DETAIL.grain, compare: DETAIL.compare });
  let d;
  try {
    d = await api('/api/metric?' + q);
  } catch (e) {
    toast(`指标详情加载失败：${esc(e.message)}`);
    return;
  }
  if (seq !== DETAIL.seq) return;
  if (!d || d.ok === false) {
    toast(`该指标暂无数据${d && d.err ? '：' + esc(d.err) : ''}`);
    return;
  }
  DETAIL.data = d;
  DETAIL.zoom = null;
  renderDetail();
}

/* ------------------------------------------------------------ 详情：渲染 */
function renderDetail() {
  const d = DETAIL.data;
  if (!d) return;
  const meta = detailMeta(d.metric);

  $('dIcon').src = `./assets/icons/${meta.icon}`;
  $('dIcon').alt = meta.label;
  $('dTitle').textContent = meta.label;

  const gname = { day: '按日', week: '按周', month: '按月', year: '按年' }[d.grain] || '';
  const unit = d.unit || meta.unit;
  const st = d.stats || {};
  $('dSub').textContent = `${STATE.date} · ${gname}${d.range ? ` · ${d.range.from} ~ ${d.range.to}` : ''}`;

  let statTxt = '';
  if (d.intraday) {
    // 时段视图的极值指的是「单个 30 分钟桶」，不是日总量，文案要写清楚
    statTxt = `全天合计 ${valTxt(st.sum, unit)}`;
    if (st.max != null && st.peak_at) statTxt += ` · 峰值时段 ${fmtHM(st.peak_at)}（${valTxt(st.max, unit)}）`;
  } else if (d.metric === 'sleep' && d.grain === 'day' && st.total != null) {
    statTxt = `总时长 ${hm(st.total)} · 评分 ${st.score ?? '—'}`;
  } else if (st.count) {
    const bits = [];
    if (st.avg != null) bits.push(`均值 ${valTxt(st.avg, unit)}`);
    if (st.min != null && st.max != null) bits.push(`${valTxt(st.min)} ~ ${valTxt(st.max)}`);
    if (st.sum != null && d.metric !== 'sleep') bits.push(`合计 ${valTxt(st.sum, unit)}`);
    statTxt = bits.join(' · ');
  }
  $('dStat').textContent = statTxt;

  /* 说明条：日视图拿不到原始切片时，明确告诉用户下面画的是日汇总趋势 */
  const note = $('dNote');
  if (d.intraday_missing) {
    note.hidden = false;
    note.textContent = '这一天只同步到日汇总，没有 00:00~24:00 的分时段切片；下方显示的是近 30 天日汇总趋势。拉取最近 30 天的同步后即可看到时段分布。';
  } else if (d.intraday && (d.stats || {}).active === 0) {
    note.hidden = false;
    note.textContent = '这一天有步数总量，但各时段切片都是 0，可能是设备补传了汇总而没有明细。';
  } else {
    note.hidden = true;
    note.textContent = '';
  }

  /* 步数 / 活动热量只有柱状形态：日视图是 30 分钟时段分布，周月年是按天/按月聚合。
     给一张折线图反而看不出「几点在动」，形态切换与叠加对比都收起来。 */
  const barOnly = !!d.intraday || d.metric === 'steps' || d.metric === 'calories';
  toggleCtl($('dModes'), !barOnly);
  toggleCtl($('dCompare'), !barOnly);

  // 切换粒度后可选叠加项会变（日汇总指标在单日视图里没意义），每次渲染都对齐一遍
  fillCompare();
  renderExtrema(d);
  renderDetailChart(d);
  renderDayCards(d);
  renderRelated(d);
  renderRef(d);
  renderRaw(d);
}

/* hideCtl 把控件连同自定义下拉的外壳一起藏掉：
   原生 <select> 被 CSelect 塞进了 .cs 里，只藏 select 会留下一个空框。 */
function toggleCtl(el, show) {
  if (!el) return;
  const host = el.closest('.cs') || el;
  host.hidden = !show;
}

function renderExtrema(d) {
  const box = $('dExtrema');
  const list = (d.extrema || []).slice();
  if (d.abnormal) {
    list.push({
      kind: 'abn', label: d.abnormal.label, value: d.abnormal.count, unit: '次',
      text: '点击定位首条', at: null,
    });
  }
  if (!list.length) { box.innerHTML = ''; return; }
  box.innerHTML = list.map((x, i) => `
    <button class="dpill${x.kind === 'abn' ? ' abn' : ''}" type="button" data-i="${i}">
      <span>${esc(x.label)}</span><b>${esc(valTxt(x.value, x.unit))}</b>
      ${x.text ? `<span class="t">${esc(x.text)}</span>` : ''}
    </button>`).join('');
  box.onclick = (e) => {
    const b = e.target.closest('.dpill');
    if (!b) return;
    const x = list[+b.dataset.i];
    Array.from(box.children).forEach((c) => c.classList.toggle('on', c === b));
    if (x && x.at != null) focusAt(x.at);
    else toast('异常次数按区间统计，切到「日」粒度可逐条定位');
  };
}

/* 距离：不足 1 公里按米显示，否则「0.00 km」这种写法等于没给信息。
   数值和单位分开返回，单位用小字排在数字右侧，跟其它三格对齐。 */
function distNum(m) {
  if (m == null || !isFinite(m)) return '—';
  return m >= 1000 ? (m / 1000).toFixed(2) : String(Math.round(m));
}
function distUnit(m) {
  return m >= 1000 ? 'km' : 'm';
}

/* 当日概览 + 融合数据源：只在步数 / 活动热量的「日」视图出现。
   周月年粒度下「当日」这个概念不成立，不显示比显示错的好。 */
function renderDayCards(d) {
  const box = $('dDay');
  const ov = d.day_overview;
  if (!ov) { box.hidden = true; box.innerHTML = ''; return; }

  const unit = d.metric === 'calories' ? 'kcal' : '步';
  const pct = Math.max(0, Math.min(999, Math.round(ov.pct || 0)));
  const srcs = d.sources || [];
  const chips = srcs.map((x) => `<span class="chip ${esc(x.kind || 'other')}"><i></i>${esc(x.name)}</span>`).join('');

  box.hidden = false;
  box.innerHTML = `
    <div class="panel ddaycard">
      <h4>当日概览<span class="cap">${STATE.date}</span></h4>
      <div class="dgrid">
        <div class="dv"><span class="k">当日步数</span><span class="nb"><b>${num(ov.steps)}</b><i>步</i></span></div>
        <div class="dv"><span class="k">当日距离</span><span class="nb"><b>${distNum(ov.distance_m)}</b><i>${distUnit(ov.distance_m)}</i></span></div>
        <div class="dv"><span class="k">活动热量</span><span class="nb"><b>${num(ov.calories)}</b><i>kcal</i></span></div>
        <div class="dv"><span class="k">${ov.goal_label || '目标完成度'}</span><span class="nb"><b>${pct}</b><i>%</i></span>
          <div class="dbar2"><i style="width:${Math.min(100, pct)}%"></i></div></div>
      </div>
    </div>
    <div class="panel ddaycard">
      <h4>融合数据源<span class="cap">${srcs.length ? srcs.length + ' 台设备' : '单一来源'}</span></h4>
      ${srcs.length
        ? `<p class="ddnote">图表区数据由以下多数据源经融合计算后得出</p><div class="dsrc">${chips}</div>`
        : '<p class="ddnote">这一天没有设备合并记录，图表数据来自单一来源。</p>'}
      ${ov.span ? `<p class="ddinline">${ov.span} 有活动记录 · 同一时段跨设备取最大值，不重复累加</p>` : ''}
      <p class="ddinline">单位 ${unit}，按 30 分钟时段聚合。</p>
    </div>`;
}

function renderRelated(d) {
  const box = $('dRelated');
  // 距离 / 热量 / 步数已经在上面的「当日概览」里，这里不再重复一遍
  const dup = d.intraday ? ['距离', '活动热量', '步数', '总热量'] : [];
  const rel = (d.related || []).filter((r) => !dup.includes(r.label));
  if (!rel.length) { box.innerHTML = ''; return; }
  box.innerHTML = rel.map((r) => {
    const link = r.metric ? ' link' : '';
    return `<div class="r${link}"${r.metric ? ` data-metric="${esc(r.metric)}" tabindex="0" role="button"` : ''}>
      <div class="k">${esc(r.label)}</div>
      <div class="v num">${esc(r.value)}<span class="u">${esc(r.unit || '')}</span></div>
    </div>`;
  }).join('');
  box.onclick = (e) => {
    const r = e.target.closest('.r[data-metric]');
    if (r) openDetail(r.dataset.metric);
  };
}

function renderRef(d) {
  const box = $('dRef');
  const r = d.ref || {};
  // 没有参考区间的指标（步数 / 楼层 / 距离）留一个空面板在网格里很扎眼，
  // 连面板一起藏掉，右列会自动补满。
  if (!r.title) { box.hidden = true; box.innerHTML = ''; box.parentElement.classList.add('one'); return; }
  box.hidden = false;
  box.parentElement.classList.remove('one');
  box.innerHTML = `<h4>${esc(r.title)}</h4>
    <div class="range">${(r.items || []).map((x) => `<div class="rr"><span>${esc(x.label)}</span><span>${esc(x.range)}</span></div>`).join('')}</div>
    ${r.note ? `<p class="note">${esc(r.note)}</p>` : ''}`;
}

function isAbnormal(metric, v) {
  if (v == null) return false;
  switch (metric) {
    case 'spo2': return v < 95;
    case 'heart_rate': return v > 100 || v < 50;
    case 'stress': return v >= 80;
    case 'rest_hr': return v > 100;
    default: return false;
  }
}

function renderRaw(d) {
  const wrap = $('dRawWrap');
  const empty = $('dRawEmpty');
  const filter = $('dRawFilter');
  const btn = $('dRawToggle');
  const raw = d.raw;
  if (!raw || !raw.items || !raw.items.length) {
    wrap.hidden = true;
    filter.hidden = true;
    btn.setAttribute('aria-expanded', 'false');
    empty.hidden = false;
    empty.textContent = d.grain === 'year'
      ? '按年粒度不提供逐条采样，切到「日 / 周 / 月」查看'
      : '该区间没有原始采样';
    return;
  }
  empty.hidden = true;
  filter.hidden = false;
  const tb = $('tRaw').querySelector('tbody');
  const items = raw.items.filter((x) => !DETAIL.rawAbn || isAbnormal(d.metric, x.v));
  const unit = d.unit || detailMeta(d.metric).unit;
  tb.innerHTML = items.map((x) => {
    const bad = isAbnormal(d.metric, x.v);
    return `<tr><td class="num">${fmtMDHM(x.ts)}</td>
      <td class="num">${valTxt(x.v, unit)}</td>
      <td class="${bad ? 'tag-abn' : 'tag-ok'}">${bad ? '偏离' : '正常'}</td></tr>`;
  }).join('') || '<tr><td colspan="3" class="empty">没有符合条件的采样</td></tr>';
  wrap.hidden = !DETAIL.rawOpen;
  btn.setAttribute('aria-expanded', DETAIL.rawOpen ? 'true' : 'false');
}

/* ------------------------------------------------------------ 详情：图表 */
function detailCfg(d) {
  const meta = detailMeta(d.metric);
  const unit = d.unit || meta.unit;
  const items = (d.items || []).filter((x) => x && x._t != null && isFinite(x.v));
  const isSlDay = d.metric === 'sleep' && d.grain === 'day';
  const isIntra = d.intraday === true;
  const isBar = isIntra || d.metric === 'steps' || d.metric === 'calories';
  let x0 = items.length ? items[0]._t : Date.now();
  let x1 = items.length ? items[items.length - 1]._t : Date.now();
  // 时段视图固定铺满 00:00 ~ 24:00：少一个桶也不该让横轴缩回去
  if (isIntra && items.length) {
    x0 = items[0]._t;
    x1 = x0 + 24 * 3600 * 1000;
  }
  DETAIL.full = { start: x0, end: x1, span: Math.max(1, x1 - x0), minSpan: Math.max(10 * 60 * 1000, (x1 - x0) / 24) };

  let xAfterTicks = null;
  const xTicks = {
    color: CSS('--mut'), maxRotation: 0, autoSkipPadding: 20, maxTicksLimit: 7,
    callback: (v) => fmtStamp(v, d.grain, x1 - x0),
  };
  if (isIntra) {
    // 只要 00:00 / 06:00 / 12:00 / 18:00 / 24:00 五个刻度，
    // 自动抽稀会给出 03:30、11:00 这类对不上整点的位置。
    const base = x0;
    xTicks.maxTicksLimit = undefined;
    xTicks.autoSkip = false;
    xTicks.callback = (v) => `${pad(Math.round((v - base) / 3600000))}:00`;
    // afterBuildTicks 挂在 scale 上，不是 ticks 上；放错位置会被静默忽略，
    // 刻度又会退回自动抽稀出的 03:00 / 08:00 这种位置。
    xAfterTicks = (ax) => {
      ax.ticks = [0, 6, 12, 18, 24].map((h) => ({ value: base + h * 3600 * 1000 }));
    };
  } else if ((d.grain === 'week' || d.grain === 'month' || d.grain === 'year') && items.length > 1) {
    /* 周 / 月 / 年都是线性毫秒轴，自动刻度按毫秒平分，会落到「7/26 01:20」
       这种跟日期毫无关系的位置。这里直接拿数据点当刻度：周点落在整周、
       月点落在月初、年点落在年初，横轴才对得上「这是哪一周、哪一月」。 */
    const k = Math.max(1, Math.ceil(items.length / 5));
    const pick = [];
    for (let i = 0; i < items.length; i += k) pick.push(items[i]._t);
    const last = items[items.length - 1]._t;
    if (pick[pick.length - 1] !== last) {
      // 末点离前一个刻度不足半个步长就并进去，免得右端两根刻度挤在一起
      if (pick.length > 1 && last - pick[pick.length - 1] < (pick[1] - pick[0]) * 0.5) pick.pop();
      pick.push(last);
    }
    xTicks.maxTicksLimit = undefined;
    xTicks.autoSkip = false;
    xAfterTicks = (ax) => { ax.ticks = pick.map((v) => ({ value: v })); };
  }
  const yBase = {
    grid: { color: CSS('--bd2'), drawTicks: false }, border: { display: false },
    ticks: { color: CSS('--mut'), maxTicksLimit: 5, padding: 6 },
  };

  const datasets = [];
  let type = 'line';

  if (isBar) {
    /* 品牌绿竖向圆角柱：时段分布与按天/按月聚合都用它。
       data 显式写成 {x,y}，配合线性横轴才能让柱子落在正确的时刻上。 */
    type = 'bar';
    datasets.push({
      label: meta.label,
      data: items.map((x) => ({ x: x._t, y: x.v })),
      backgroundColor: hexA(meta.color, .82),
      hoverBackgroundColor: meta.color,
      borderRadius: 4, borderSkipped: false,
      maxBarThickness: isIntra ? 15 : 30,
      barPercentage: .92, categoryPercentage: .98,
      parsing: false, normalized: true,
    });
  } else if (DETAIL.mode === 'range' && !isSlDay) {
    type = 'bar';
    // 一个桶里只有一条采样时 lo==hi，柱高是 0，整块图会空着；
    // 给个最小可见高度，让人看得见"有数据"。
    const vsAll = items.map((x) => x.v).filter((v) => isFinite(v));
    const minBar = vsAll.length
      ? Math.max((Math.max(...vsAll) - Math.min(...vsAll)) * 0.008, 0.4)
      : 0.5;
    datasets.push({
      label: meta.label,
      data: items.map((x) => {
        const lo = x.lo == null ? x.v : x.lo;
        const hi = x.hi == null ? x.v : x.hi;
        const flat = Math.abs(hi - lo) < 1e-9;
        return { x: x._t, y: [flat ? lo - minBar : lo, flat ? hi + minBar : hi] };
      }),
      backgroundColor: hexA(meta.color, .28),
      borderColor: meta.color,
      borderWidth: 1, borderRadius: 3, borderSkipped: false,
      barPercentage: .72, categoryPercentage: .9,
    });
  } else if (isSlDay) {
    const pts = items.map((x) => ({ x: x._t, y: x.v }));
    datasets.push({
      label: '睡眠分期', data: pts, borderColor: meta.color, borderWidth: 2,
      pointRadius: 0, pointHoverRadius: 3, fill: false, tension: 0, stepped: 'after',
      parsing: false, normalized: true,
    });
  } else {
    const pts = items.map((x) => ({ x: x._t, y: x.v }));
    datasets.push({
      label: meta.label, data: pts,
      borderColor: meta.color, borderWidth: 1.8, fill: true,
      backgroundColor: grad('cDetail', meta.color, '34'),
      pointRadius: 0, pointHoverRadius: 3.5, pointHoverBorderWidth: 2,
      pointHoverBackgroundColor: '#fff', pointHoverBorderColor: meta.color,
      tension: 0.26, parsing: false, normalized: true,
    });
  }

  const cmpi = (d.compare && d.compare.items) || [];
  const hasCmp = cmpi.length > 0;
  if (hasCmp) {
    const cm = detailMeta(d.compare.metric);
    const cpts = cmpi.filter((x) => x && isFinite(x.v)).map((x) => ({ x: x._t, y: x.v }));
    if (cpts.length) {
      datasets.push({
        label: d.compare.label, data: cpts, type: 'line', yAxisID: 'y1',
        borderColor: cm.color, borderWidth: 1.3, borderDash: [4, 3], fill: false,
        pointRadius: 0, pointHoverRadius: 0, tension: 0.25, parsing: false, normalized: true,
      });
    }
  }

  const scales = {
    x: {
      type: 'linear', min: x0, max: x1, grid: { display: false }, border: { display: false }, ticks: xTicks,
      ...(xAfterTicks ? { afterBuildTicks: xAfterTicks } : {}),
    },
    y: yBase,
  };

  // Y 轴范围按数据自适应。柱状形态默认从 0 起，血氧 92~100 会被压成贴底一条线，
  // 只能看出"没掉下去"，看不出起伏。
  if (!isSlDay) {
    const vals = items.map((x) => x.v).filter((v) => isFinite(v));
    if (vals.length) {
      const zeroBase = d.metric === 'steps' || d.metric === 'calories';
      let { lo, hi } = niceRange(Math.min(...vals), Math.max(...vals), zeroBase);
      // 百分比类指标别越界到负值或超过 100
      if (d.metric === 'spo2' || d.metric === 'stress') {
        lo = Math.max(0, lo);
        hi = Math.min(100, hi);
      }
      if (d.metric === 'heart_rate' || d.metric === 'rest_hr') lo = Math.max(20, lo);
      if (hi <= lo) hi = lo + 1;
      scales.y = { ...yBase, min: lo, max: hi };
    }
  }
  if (isSlDay) {
    scales.y = {
      ...yBase, min: 1.5, max: 5.5,
      // min/max 留了上下半格的余量，自动刻度会落在 1.5/2.5/3.5…，映射出来全是空标签。
      // 这里直接指定整数分期刻度，阶梯图才对得上「深睡/浅睡/REM/清醒」。
      afterBuildTicks: (axis) => {
        axis.ticks = [2, 3, 4, 5].map((v) => ({ value: v }));
      },
      ticks: {
        color: CSS('--mut'), padding: 6,
        callback: (v) => SL_LABEL[v] || '',
      },
    };
  } else if (hasCmp && datasets.length > 1) {
    scales.y1 = {
      position: 'right', grid: { display: false }, border: { display: false },
      ticks: { color: CSS('--mut'), maxTicksLimit: 4, padding: 4 },
    };
  }

  const labelOf = (c) => {
    const ds = c.dataset || {};
    const v = c.parsed.y;
    if (isSlDay) return ` ${SL_LABEL[Math.round(v)] || '—'}`;
    const u = ds.yAxisID === 'y1' ? (d.compare ? d.compare.unit : '') : unit;
    if (isBar) return ` ${valTxt(v, u)}`;
    return ` ${ds.label || meta.label}：${valTxt(v, u)}`;
  };

  /* 时段柱悬停要报「19:15 - 19:30」这种区间，而不是一个孤零零的时刻 */
  const tipTitle = (c) => {
    if (!c.length) return '';
    if (isIntra) {
      const it = items[c[0].dataIndex];
      if (it && it.from != null && it.to != null) return `${fmtHM(it.from)} - ${fmtHM(it.to)}`;
    }
    return fmtStamp(c[0].parsed.x, d.grain, x1 - x0);
  };

  return {
    type,
    data: { datasets },
    options: {
      responsive: true, maintainAspectRatio: false,
      animation: false, animations: false,
      interaction: { mode: 'nearest', intersect: false, axis: 'x' },
      plugins: {
        legend: { display: false },
        tooltip: {
          callbacks: {
            title: tipTitle,
            label: labelOf,
          },
        },
      },
      scales,
    },
  };
}

/* niceRange 把数据范围取整到好看的档位。
   单日静息心率这类只有一个值的数据，min==max，直接给轴会压成一段空白，
   所以至少在轴上留出两档。 */
function niceRange(vmin, vmax, zeroBase) {
  const lo0 = zeroBase ? 0 : vmin;
  const hi0 = zeroBase ? Math.max(vmax, 1) : vmax;
  const raw = Math.max(hi0 - lo0, 1e-6);
  const steps = [1, 2, 5, 10, 20, 25, 50, 100, 200, 500, 1000, 2000, 5000, 10000];
  let step = steps[steps.length - 1];
  for (const s of steps) {
    if (raw / s <= 6) { step = s; break; }
  }
  const lo = zeroBase ? 0 : Math.floor(lo0 / step) * step;
  let hi = Math.ceil(hi0 / step) * step;
  if (hi - lo < step * 2) hi = lo + step * 2;
  return { lo, hi };
}

function hexA(hex, a) {
  const h = String(hex).replace('#', '');
  const n = h.length === 3 ? h.split('').map((c) => c + c).join('') : h;
  const r = parseInt(n.slice(0, 2), 16), g = parseInt(n.slice(2, 4), 16), b = parseInt(n.slice(4, 6), 16);
  return `rgba(${r},${g},${b},${a})`;
}

function renderDetailChart(d) {
  const cfg = detailCfg(d);
  mk('cDetail', cfg);
  const ch = charts['cDetail'];
  if (ch && DETAIL.zoom) {
    ch.options.scales.x.min = DETAIL.zoom.min;
    ch.options.scales.x.max = DETAIL.zoom.max;
    ch.update('none');
  }

  const meta = detailMeta(d.metric);
  const barCls = d.intraday ? '每根柱 = 30 分钟时段步数' : (d.metric === 'steps' || d.metric === 'calories' ? '每根柱 = 当日 / 当月合计' : '');
  const bits = [`<span><i style="background:${meta.color}"></i>${meta.label}${DETAIL.mode === 'range' && !barCls ? '（区间）' : ''}</span>`];
  if (d.compare && (d.compare.items || []).length) {
    const cm = detailMeta(d.compare.metric);
    bits.push(`<span><i style="background:${cm.color}"></i>${d.compare.label}</span>`);
  }
  if (barCls) bits.push(`<span style="color:var(--mut)">${barCls}</span>`);
  else if (DETAIL.mode === 'range') bits.push('<span style="color:var(--mut)">每根柱 = 该时间段的 Min ~ Max</span>');
  $('dLegend').innerHTML = bits.join('');
}

function applyZoom(a, b) {
  const ch = charts['cDetail'];
  if (!ch || !DETAIL.full) return;
  const full = DETAIL.full;
  let lo = a, hi = b;
  let span = Math.max(full.minSpan, Math.min(full.span, hi - lo));
  if (lo < full.start) lo = full.start;
  if (lo + span > full.end) lo = full.end - span;
  if (lo < full.start) lo = full.start;
  hi = lo + span;
  DETAIL.zoom = { min: lo, max: hi };
  ch.options.scales.x.min = lo;
  ch.options.scales.x.max = hi;
  ch.update('none');
}

function resetZoom() {
  const ch = charts['cDetail'];
  DETAIL.zoom = null;
  if (!ch || !DETAIL.full) return;
  ch.options.scales.x.min = DETAIL.full.start;
  ch.options.scales.x.max = DETAIL.full.end;
  ch.update('none');
  document.querySelectorAll('#dExtrema .dpill.on').forEach((e) => e.classList.remove('on'));
}

/* 极值标签 → 把横轴锁到该点附近，前后各留 1/12 个可视跨度 */
function focusAt(at) {
  if (!DETAIL.full) return;
  const span = DETAIL.zoom ? (DETAIL.zoom.max - DETAIL.zoom.min) : DETAIL.full.span;
  const w = Math.max(DETAIL.full.minSpan, span / 6);
  applyZoom(at - w / 2, at + w / 2);
}

function bindDetailChart() {
  const el = $('cDetail');
  if (!el || el.__bound) return;
  el.__bound = true;

  el.addEventListener('wheel', (ev) => {
    if (!DETAIL.open || !DETAIL.full) return;
    const ch = charts['cDetail'];
    if (!ch || !ch.scales || !ch.scales.x) return;
    ev.preventDefault();
    const s = ch.scales.x;
    const rect = ch.canvas.getBoundingClientRect();
    const px = ev.clientX - rect.left;
    const at = s.getValueForPixel(px);
    const span = s.max - s.min;
    const k = ev.deltaY > 0 ? 1.28 : 1 / 1.28;
    const nspan = Math.max(DETAIL.full.minSpan, Math.min(DETAIL.full.span, span * k));
    let a = at - (at - s.min) * (nspan / span);
    applyZoom(a, a + nspan);
  }, { passive: false });

  let drag = null;
  el.addEventListener('pointerdown', (ev) => {
    if (!DETAIL.open || ev.button !== 0) return;
    const ch = charts['cDetail'];
    if (!ch || !ch.scales || !ch.scales.x) return;
    const s = ch.scales.x;
    drag = { x: ev.clientX, min: s.min, max: s.max, left: s.left, width: s.right - s.left };
    el.setPointerCapture(ev.pointerId);
    el.style.cursor = 'grabbing';
  });
  el.addEventListener('pointermove', (ev) => {
    if (!drag) return;
    const perMs = drag.width / Math.max(1, drag.max - drag.min);
    const dms = (ev.clientX - drag.x) / perMs;
    applyZoom(drag.min - dms, drag.max - dms);
  });
  const endDrag = () => {
    drag = null;
    el.style.cursor = '';
  };
  el.addEventListener('pointerup', endDrag);
  el.addEventListener('pointercancel', endDrag);
  el.addEventListener('dblclick', resetZoom);
}

/* ------------------------------------------------------------ 详情：开关 */
// 日汇总类指标（步数/热量/静息心率）只有每天一个值。
// 主图是单日高频曲线时叠上去就是一条水平线，看看就好，不如不给这个选项。
const DAILY_ONLY = { steps: 1, calories: 1, rest_hr: 1, sleep: 1 };

function compareOptions() {
  const all = COMPARE_OPTS[DETAIL.metric] || [['', '不叠加']];
  if (DETAIL.grain !== 'day') return all;
  return all.filter(([v]) => !v || !DAILY_ONLY[v]);
}

function fillCompare() {
  const sel = $('dCompare');
  const opts = compareOptions();
  // 当前选中的叠加项在新粒度下不可用时，退回「不叠加」，别留一个空下拉
  if (DETAIL.compare && !opts.some(([v]) => v === DETAIL.compare)) DETAIL.compare = '';
  sel.innerHTML = opts.map(([v, t]) => `<option value="${v}">${t}</option>`).join('');
  sel.value = DETAIL.compare || '';
  if (window.CSelect) {
    if (!sel.__cs) window.CSelect.enhance(sel);
    else window.CSelect.refresh(sel);
  }
}

function setSeg(id, key, value) {
  const box = $(id);
  if (!box) return;
  Array.from(box.querySelectorAll('button')).forEach((b) => {
    b.classList.toggle('on', String(b.dataset[key]) === String(value));
  });
}

function openDetail(metric) {
  const meta = detailMeta(metric);
  DETAIL.open = true;
  DETAIL.metric = metric;
  DETAIL.grain = 'day';
  DETAIL.mode = 'line';
  DETAIL.compare = '';
  DETAIL.zoom = null;
  DETAIL.rawOpen = false;
  DETAIL.rawAbn = false;

  $('homeView').hidden = true;
  $('detailView').hidden = false;
  window.scrollTo(0, 0);

  setSeg('dGrain', 'g', 'day');
  setSeg('dModes', 'm', 'line');
  fillCompare();
  $('dTitle').textContent = meta.label;
  $('dSub').textContent = '加载中…';
  $('dStat').textContent = '';
  $('dExtrema').innerHTML = '';
  $('dRelated').innerHTML = '';
  $('dDay').hidden = true;
  $('dDay').innerHTML = '';
  $('dNote').hidden = true;
  $('dNote').textContent = '';
  $('dRef').innerHTML = '';
  $('dRawWrap').hidden = true;
  $('dRawFilter').hidden = true;
  $('dRawEmpty').hidden = true;

  bindDetailChart();
  loadDetail();
}

function closeDetail() {
  if (!DETAIL.open) return;
  DETAIL.open = false;
  $('detailView').hidden = true;
  $('homeView').hidden = false;
  if (charts['cDetail']) {
    try { charts['cDetail'].destroy(); } catch (e) { /* 忽略 */ }
    delete charts['cDetail'];
  }
}

function bindDetailUI() {
  $('dBack').onclick = closeDetail;
  $('dToday').onclick = () => {
    const target = STATE.defaultDate || STATE.date;
    if (target) {
      goToDate(target, { from: 'detail-today' });
      loadDetail();
      toast(`已回到 ${esc(target)}`);
    }
  };

  $('dGrain').onclick = (e) => {
    const b = e.target.closest('button[data-g]');
    if (!b || b.dataset.g === DETAIL.grain) return;
    DETAIL.grain = b.dataset.g;
    setSeg('dGrain', 'g', DETAIL.grain);
    loadDetail();
  };

  $('dModes').onclick = (e) => {
    const b = e.target.closest('button[data-m]');
    if (!b || b.dataset.m === DETAIL.mode) return;
    DETAIL.mode = b.dataset.m;
    setSeg('dModes', 'm', DETAIL.mode);
    DETAIL.zoom = null;
    if (DETAIL.data) renderDetailChart(DETAIL.data);
  };

  $('dCompare').onchange = (e) => {
    DETAIL.compare = e.target.value;
    loadDetail();
  };

  $('dRawToggle').onclick = () => {
    DETAIL.rawOpen = !DETAIL.rawOpen;
    if (DETAIL.data) renderRaw(DETAIL.data);
  };
  $('dRawAbn').onchange = (e) => {
    DETAIL.rawAbn = e.target.checked;
    if (DETAIL.data) renderRaw(DETAIL.data);
  };

  /* Esc：先关弹窗，再退详情。日历/设置打开时交给它们自己处理。 */
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    if (!$('loginFold').hidden || !$('setFold').hidden || CAL.open) return;
    if (DETAIL.open) closeDetail();
  });

  /* 目标环下钻：与指标卡同一套事件委托 */
  const rings = $('rings');
  rings.addEventListener('click', (e) => {
    const r = e.target.closest('.ring[data-metric]');
    if (r) openDetail(r.dataset.metric);
  });
  rings.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const r = e.target.closest('.ring[data-metric]');
    if (r) { e.preventDefault(); openDetail(r.dataset.metric); }
  });

  /* 卡片下钻：事件委托，键盘 Enter/Space 同效 */
  const cards = $('cards');
  cards.addEventListener('click', (e) => {
    const c = e.target.closest('.card[data-metric]');
    if (c) openDetail(c.dataset.metric);
  });
  cards.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const c = e.target.closest('.card[data-metric]');
    if (c) { e.preventDefault(); openDetail(c.dataset.metric); }
  });
}
