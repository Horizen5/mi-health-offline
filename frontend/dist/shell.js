/* ==========================================================================
   桌面壳层逻辑：左下角账号栏 + 二维码登录 + 同步
   与看板（app.js）解耦，只通过 window.__dash 触发刷新。
   ========================================================================== */
(function () {
  const $ = (id) => document.getElementById(id);
  const G = () => (window.go && window.go.main && window.go.main.App) || null;

  let st = null;          // 最近一次 AppStatus
  let pollTimer = 0;      // 扫码状态轮询
  let busy = false;       // 同步进行中

  function nowHM() {
    return new Date().toLocaleTimeString('zh-CN', { hour12: false });
  }

  function logLine(text) {
    const box = $('lgLog');
    if (!box) return;
    const line = `[${nowHM()}] ${text}`;
    box.textContent = box.textContent ? box.textContent + '\n' + line : line;
    box.scrollTop = box.scrollHeight;
    while (box.textContent.split('\n').length > 220) {
      box.textContent = box.textContent.split('\n').slice(1).join('\n');
    }
  }

  function setState(text, kind) {
    const el = $('lgState');
    if (!el) return;
    el.textContent = text;
    el.className = 'lgstate' + (kind ? ' ' + kind : '');
  }

  function fmtTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    const p = (n) => String(n).padStart(2, '0');
    return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }

  /* ------------------------------------------------------------ 账号栏 */

  function renderBar() {
    const bar = $('acctBar');
    if (!bar || !st) return;
    const logged = !!st.logged_in;
    bar.classList.toggle('on', logged);
    $('acctTitle').textContent = logged ? '小米账号 ' + st.user_id : '未登录';
    $('acctSub').textContent = logged
      ? (st.last_sync ? '已同步 ' + fmtTime(st.last_sync) : '点击同步数据')
      : '点击登录并同步数据';
    bar.title = logged
      ? `账号 ${st.user_id} · 数据库 ${st.db_path || '空'} · v${st.version}`
      : '点击扫码登录小米运动健康';
  }

  async function refreshStatus() {
    const app = G();
    if (!app) return;
    try {
      st = await app.AppStatus();
      renderBar();
    } catch (e) {
      console.warn('AppStatus 失败', e);
    }
  }

  /* ------------------------------------------------------------ 二维码 */

  function stopPoll() {
    if (pollTimer) {
      clearInterval(pollTimer);
      pollTimer = 0;
    }
  }

  function startPoll() {
    stopPoll();
    const app = G();
    if (!app) return;
    pollTimer = setInterval(async () => {
      try {
        const s = await app.CheckLoginStatus();
        if (!s) return;
        if (s.logged_in) {
          stopPoll();
          setState(`登录成功：账号 ${s.user_id}，可以开始同步了`, 'ok');
          logLine(`登录成功，账号 ${s.user_id}`);
          await refreshStatus();
          return;
        }
        if (s.message) setState(s.message, s.status === 'failed' ? 'err' : '');
        if (s.status === 'expired' || s.status === 'failed') {
          stopPoll();
          if (s.status === 'failed') logLine('登录失败：' + s.message);
        }
      } catch (e) {
        stopPoll();
        setState('查询扫码状态失败：' + e, 'err');
      }
    }, 1600);
  }

  async function genQR() {
    const app = G();
    if (!app) return;
    const btn = $('lgGen');
    btn.disabled = true;
    setState('正在向小米账号服务申请二维码…');
    try {
      const qr = await app.GetLoginQRCode();
      const img = $('lgQR');
      img.src = qr.image;
      img.hidden = false;
      $('lgQRph').hidden = true;
      setState('请用「小米运动健康」App 扫码，并在手机上确认登录');
      logLine('二维码已生成，等待扫码（有效期约 5 分钟）');
      startPoll();
    } catch (e) {
      setState('获取二维码失败：' + e, 'err');
      logLine('获取二维码失败：' + e);
    } finally {
      btn.disabled = false;
    }
  }

  /* ------------------------------------------------------------ 同步 */

  async function doSync() {
    const app = G();
    if (!app || busy) return;
    if (!st || !st.logged_in) {
      setState('请先扫码登录，再同步数据', 'err');
      return;
    }
    const days = Number($('lgDays').value || 30);
    busy = true;
    $('lgSync').disabled = true;
    $('lgGen').disabled = true;
    setState(`正在同步最近 ${days} 天数据，请稍候…`);
    logLine(`开始同步（${days} 天）`);
    try {
      const res = await app.SyncHealthData(days);
      const c = (res && res.counts) || {};
      logLine(`同步完成：日汇总 ${c.daily_activity || 0} 天，睡眠 ${c.sleep || 0} 段，` +
        `心率 ${c.heart_rate || 0} 条，血氧 ${c.spo2 || 0} 条，压力 ${c.stress || 0} 条，运动 ${c.workouts || 0} 条`);
      if (res && res.errors && res.errors.length) {
        res.errors.slice(0, 5).forEach((x) => logLine('警告：' + x));
      }
      setState('同步完成，正在刷新看板…', 'ok');
      await refreshStatus();

      // 重新打开看板并定位到最新有数据的一天（日期下拉也会重新生成）
      try {
        const h = await fetch('/api/health', { cache: 'no-store' }).then((r) => r.json());
        const latest = h && h.default_date;
        setTimeout(() => {
          if (latest) location.replace('/?date=' + encodeURIComponent(latest));
          else location.reload();
        }, 900);
      } catch (e) {
        setTimeout(() => location.reload(), 900);
      }
    } catch (e) {
      setState('同步失败：' + e, 'err');
      logLine('同步失败：' + e);
    } finally {
      busy = false;
      $('lgSync').disabled = false;
      $('lgGen').disabled = false;
    }
  }

  /* ------------------------------------------------------------ 模态框 */

  function openModal() {
    $('loginFold').hidden = false;
    refreshStatus().then(() => {
      if (st && st.logged_in) {
        setState(`已登录（账号 ${st.user_id}），选择天数后点击「立即同步」`, 'ok');
      } else {
        genQR();
      }
    });
  }

  function closeModal() {
    $('loginFold').hidden = true;
    stopPoll();
  }

  /* ------------------------------------------------------------ 初始化 */

  function bind() {
    $('acctBar').addEventListener('click', openModal);
    $('loginFold').addEventListener('mousedown', (e) => {
      if (!e.target.closest('.loginbox')) closeModal();
    });
    $('lgClose').addEventListener('click', closeModal);
    $('lgGen').addEventListener('click', genQR);
    $('lgSync').addEventListener('click', doSync);
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !$('loginFold').hidden) closeModal();
    });

    if (window.runtime && window.runtime.EventsOn) {
      window.runtime.EventsOn('app:log', (e) => {
        if (e && e.text) logLine(e.text);
      });
      window.runtime.EventsOn('app:data-updated', () => {
        if (window.__dash && window.__dash.reload) window.__dash.reload();
      });
    }
  }

  async function boot() {
    bind();
    await refreshStatus();
    if (!G()) {
      setState('后端绑定未就绪（window.go 不存在）', 'err');
      logLine('未检测到 Wails 绑定，登录/同步不可用');
    }
    // 自检打点：让无人值守验收能确认壳层与账号栏都活着
    try {
      const app = G();
      if (app) { autoTest(app); }
      if (app) {
        app.FrontendReady(JSON.stringify({
          stage: 'shell-ready',
          loggedIn: !!(st && st.logged_in),
          user: st ? st.user_id : '',
          dbRows: st ? st.db_rows : 0,
          size: window.innerWidth + 'x' + window.innerHeight,
          cards: document.querySelectorAll('.card').length,
          rings: document.querySelectorAll('.ring').length,
        }));
      }
    } catch (e) { /* ignore */ }
  }

  // 界面自检：exe 同级存在 ui_autotest.flag 时，自动打开弹窗并出码，把结果写进就绪标记
  async function autoTest(app) {
    try {
      if (!(await app.UIAutoTest())) return;
      logLine('自检：自动打开登录弹窗');
      openModal();
      const deadline = Date.now() + 12000;
      let qrW = 0;
      while (Date.now() < deadline) {
        const img = $('lgQR');
        if (img && !img.hidden && img.naturalWidth > 0) { qrW = img.naturalWidth; break; }
        await new Promise((r) => setTimeout(r, 300));
      }
      const ok = qrW > 100 && !$('loginFold').hidden;
      setState(ok ? `自检通过：二维码 ${qrW}px` : '自检失败：二维码未生成', ok ? 'ok' : 'err');
      logLine(ok ? `自检通过，二维码 ${qrW}px` : '自检失败');
      let api = null;
      try { api = await fetch('/api/health', { cache: 'no-store' }).then((r) => r.json()); } catch (e) { api = { err: String(e) }; }
      app.FrontendReady(JSON.stringify({
        stage: ok ? 'autotest-ok' : 'autotest-fail',
        qrPx: qrW,
        modalOpen: !$('loginFold').hidden,
        loggedIn: !!(st && st.logged_in),
        statusDbRows: st ? st.db_rows : 0,
        statusDb: st ? st.db_path : '',
        apiRows: api ? api.rows : null,
        apiDb: api ? api.db_name : null,
        heroDate: $('heroDate').textContent,
        ringText: $('rings').innerText.replace(/\s+/g, ' ').slice(0, 60),
        cardText: $('cards').innerText.replace(/\s+/g, ' ').slice(0, 60),
        size: window.innerWidth + 'x' + window.innerHeight,
      }));
    } catch (e) {
      logLine('自检异常：' + e);
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
