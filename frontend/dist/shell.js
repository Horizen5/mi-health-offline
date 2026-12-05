/* ==========================================================================
   桌面壳层逻辑：左下角账号栏 + 登录/同步模态框
   --------------------------------------------------------------------------
   与看板（app.js）解耦，只通过 window.__dash 触发刷新。
   弹窗严格区分「未登录 / 已登录」两种形态：
     未登录 → 只有二维码 + 状态胶囊 + 次要的「刷新二维码」
     已登录 → 账号卡 + 同步范围分段器 + 居中橙色「立即同步」
   日志默认收起，只由「查看日志」折叠开关展开。
   ========================================================================== */
(function () {
  const $ = (id) => document.getElementById(id);
  const G = () => (window.go && window.go.main && window.go.main.App) || null;

  const QR_TTL = 4.5 * 60 * 1000;   // 二维码有效期（服务端约 5 分钟），期内不重复申请

  let st = null;        // 最近一次 AppStatus
  let pollTimer = 0;    // 扫码状态轮询
  let busy = false;     // 同步进行中
  let qrBusy = false;   // 二维码申请中（单飞，防止连点/定时器叠加重复刷新）
  let qrSeq = 0;        // 申请序号，丢弃过期回包
  let qrAt = 0;         // 本次二维码生成时间
  let autoSynced = false;

  const nowHM = () => new Date().toLocaleTimeString('zh-CN', { hour12: false });

  /* ------------------------------------------------------------ 日志（折叠） */

  function logLine(text) {
    const box = $('lgLog');
    if (!box) return;
    const line = `[${nowHM()}] ${text}`;
    box.textContent = box.textContent ? `${box.textContent}\n${line}` : line;
    box.scrollTop = box.scrollHeight;
    const lines = box.textContent.split('\n');
    if (lines.length > 220) box.textContent = lines.slice(-220).join('\n');
    // 注意：这里绝不主动展开日志，展开与否完全交给用户
  }

  function toggleLog(force) {
    const box = $('lgLog');
    const btn = $('lgLogBtn');
    if (!box || !btn) return;
    const open = typeof force === 'boolean' ? force : box.hidden;
    box.hidden = !open;
    btn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) box.scrollTop = box.scrollHeight;
  }

  function setState(text, kind) {
    const el = $('lgState');
    if (!el) return;
    const t = (text || '').trim();
    el.textContent = t;
    el.className = 'lgmsg' + (kind ? ' ' + kind : '');
    el.hidden = t === '';
  }

  function fmtTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    const p = (n) => String(n).padStart(2, '0');
    return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }

  const isLoggedIn = () => !!(st && st.logged_in);

  /* ------------------------------------------------------------ 账号栏 */

  function renderBar() {
    const bar = $('acctBar');
    if (!bar || !st) return;
    const logged = isLoggedIn();
    bar.classList.toggle('on', logged);
    $('acctTitle').textContent = logged ? `小米账号 ${st.user_id}` : '未登录';
    $('acctSub').textContent = logged
      ? (st.last_sync ? `已同步 ${fmtTime(st.last_sync)}` : '点击同步数据')
      : '点击登录并同步数据';
    bar.title = logged
      ? `账号 ${st.user_id} · 版本 v${st.version}`
      : '点击扫码登录小米运动健康';
  }

  async function refreshStatus() {
    const app = G();
    if (!app) return;
    try {
      st = await app.AppStatus();
      renderBar();
      renderPanes();
    } catch (e) {
      console.warn('AppStatus 失败', e);
    }
  }

  /* ------------------------------------------------------------ 形态切换 */

  function renderPanes() {
    const logged = isLoggedIn();
    const guest = $('lgPaneGuest');
    const user = $('lgPaneUser');
    if (!guest || !user) return;

    guest.hidden = logged;
    user.hidden = !logged;

    $('lgSub').textContent = logged ? '已登录，可同步云端数据' : '扫码登录后即可同步';
    $('lgHint').textContent = logged
      ? '点击后拉取云端数据，仅保存在本机'
      : '扫码后自动同步最近 30 天健康数据';
    if (logged) {
      $('lgUid').textContent = `账号 ${st.user_id}`;
      $('lgUsub').textContent = st.last_sync
        ? `上次同步 ${fmtTime(st.last_sync)}`
        : '已连接小米运动健康云端';
      stopPoll();
      setState('');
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
          await refreshStatus();
          renderPanes();
          setState(`已登录：账号 ${s.user_id}`, 'ok');
          logLine(`登录成功，账号 ${s.user_id}`);
          if (!autoSynced) {
            autoSynced = true;
            setTimeout(() => { if (isLoggedIn() && !busy) doSync(); }, 700);
          }
          return;
        }
        if (s.status === 'expired') {
          stopPoll();
          qrAt = 0;                       // 过期后允许重新申请
          setState('二维码已过期，请点击「刷新二维码」', 'err');
          $('lgQR').hidden = true;
          $('lgQRph').hidden = false;
          $('lgQRph').textContent = '二维码已过期';
        } else if (s.status === 'failed') {
          stopPoll();
          setState(s.message || '扫码登录失败，请重试', 'err');
        } else if (s.message && !s.logged_in) {
          // 扫码进行中的普通提示不占版面，交给状态胶囊表达
          logLine(s.message);
        }
      } catch (e) {
        stopPoll();
        setState('查询扫码状态失败，请重试', 'err');
        logLine('查询扫码状态失败：' + e);
      }
    }, 1600);
  }

  /**
   * 生成二维码。
   * 关键修复：同一枚二维码在有效期内不重复申请 —— 旧实现在弹窗每次打开、
   * 每次状态轮询回包、每次误触时都会重新申请，表现为二维码每隔十来秒
   * 自己刷新一次（图片闪烁、手机扫码失效）。现在用「单飞 + 序号 + 有效期」
   * 三重约束：同时在途只允许一次，过期回包直接丢弃，有效期内直接复用。
   */
  async function genQR(force) {
    const app = G();
    if (!app) return;
    if (qrBusy) return;

    const img = $('lgQR');
    if (!force && qrAt && Date.now() - qrAt < QR_TTL && img && img.src && !img.hidden) {
      startPoll();          // 复用现有二维码，只恢复状态轮询
      return;
    }

    qrBusy = true;
    const seq = ++qrSeq;
    const btn = $('lgGen');
    if (btn) btn.disabled = true;
    setState('正在生成二维码…');
    try {
      const qr = await app.GetLoginQRCode();
      if (seq !== qrSeq) return;          // 已被更新的请求取代，丢弃
      img.src = qr.image;
      img.hidden = false;
      $('lgQRph').hidden = true;
      $('lgQRph').textContent = '二维码准备中…';
      qrAt = Date.now();
      setState('');
      logLine('二维码已生成，等待扫码（有效期约 5 分钟）');
      startPoll();
    } catch (e) {
      if (seq !== qrSeq) return;
      qrAt = 0;
      setState('二维码生成失败，请点击刷新重试', 'err');
      logLine('获取二维码失败：' + e);
      $('lgQRph').hidden = false;
      $('lgQRph').textContent = '生成失败，请重试';
    } finally {
      if (seq === qrSeq) {
        qrBusy = false;
        if (btn) btn.disabled = false;
      }
    }
  }

  /* ------------------------------------------------------------ 同步 */

  function getDays() {
    const on = document.querySelector('#lgDays button.on');
    const v = on ? Number(on.dataset.v) : 30;
    return Number.isFinite(v) ? v : 30;
  }

  function setDays(v) {
    document.querySelectorAll('#lgDays button').forEach((b) => {
      b.classList.toggle('on', Number(b.dataset.v) === Number(v));
    });
  }

  async function doSync() {
    const app = G();
    if (!app || busy) return;
    if (!isLoggedIn()) {
      setState('请先扫码登录', 'err');
      return;
    }
    const days = getDays();
    busy = true;
    const syncBtn = $('lgSync');
    const genBtn = $('lgGen');
    if (syncBtn) { syncBtn.disabled = true; syncBtn.textContent = '同步中…'; }
    if (genBtn) genBtn.disabled = true;
    setState(days > 0 ? `正在同步最近 ${days} 天数据…` : '正在同步全部数据，请稍候…');
    logLine(`开始同步（${days > 0 ? days + ' 天' : '全部'}）`);
    autoSynced = true;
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
      if (syncBtn) { syncBtn.disabled = false; syncBtn.textContent = '立即同步'; }
      if (genBtn) genBtn.disabled = false;
    }
  }

  /* ------------------------------------------------------------ 模态框 */

  function openModal() {
    $('loginFold').hidden = false;
    refreshStatus().then(() => {
      renderPanes();
      if (isLoggedIn()) {
        if (!st.last_sync) setState('已登录，点击「立即同步」拉取云端数据', 'ok');
        else setState('');
      } else {
        genQR(false);
      }
    });
  }

  function closeModal() {
    $('loginFold').hidden = true;
    stopPoll();
  }

  /* ------------------------------------------------------------ 初始化 */

  function bind() {
    const bar = $('acctBar');
    bar.addEventListener('click', openModal);
    bar.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openModal(); }
    });

    $('loginFold').addEventListener('mousedown', (e) => {
      if (!e.target.closest('.loginbox')) closeModal();
    });
    $('lgClose').addEventListener('click', closeModal);
    $('lgGen').addEventListener('click', () => genQR(true));
    $('lgSync').addEventListener('click', doSync);
    $('lgLogBtn').addEventListener('click', () => toggleLog());

    $('lgDays').addEventListener('click', (e) => {
      const b = e.target.closest('button[data-v]');
      if (b) setDays(b.dataset.v);
    });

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
      setState('后端尚未就绪，登录与同步暂不可用', 'err');
      logLine('未检测到 Wails 绑定，登录/同步不可用');
    }
    try {
      const app = G();
      if (app) {
        app.FrontendReady(JSON.stringify({
          stage: 'shell-ready',
          loggedIn: isLoggedIn(),
          dbRows: st ? st.db_rows : 0,
          size: `${window.innerWidth}x${window.innerHeight}`,
          cards: document.querySelectorAll('.card').length,
          rings: document.querySelectorAll('.ring').length,
          topH: [...document.querySelectorAll('.ctl > *')].map((n) => n.offsetHeight),
          logHidden: $('lgLog').hidden,
        }));
        // 自检放在最后：它会覆盖就绪标记，写入更完整的弹窗 / 顶栏几何信息
        await autoTest(app);
      }
    } catch (e) { /* ignore */ }
  }

  /* 界面自检：exe 同级存在 ui_autotest.flag 时自动开弹窗出码，结果写就绪标记 */
  async function autoTest(app) {
    try {
      if (!(await app.UIAutoTest())) return;
      openModal();
      const deadline = Date.now() + 12000;
      let qrW = 0;
      while (Date.now() < deadline) {
        const img = $('lgQR');
        if (img && !img.hidden && img.naturalWidth > 0) { qrW = img.naturalWidth; break; }
        await new Promise((r) => setTimeout(r, 300));
      }
      const guestVisible = !$('lgPaneGuest').hidden;
      const ok = qrW > 100 && !$('loginFold').hidden && guestVisible;

      // 顺带量一下 5 个顶栏控件的实际几何，确认 36px 统一
      const ctl = [...document.querySelectorAll('.ctl > *')].map((n) => ({
        id: n.id || n.className,
        w: n.offsetWidth,
        h: n.offsetHeight,
      }));
      const cal = $('btnCal');
      const closeBox = $('lgClose').getBoundingClientRect();

      app.FrontendReady(JSON.stringify({
        stage: ok ? 'autotest-ok' : 'autotest-fail',
        qrPx: qrW,
        modalOpen: !$('loginFold').hidden,
        guestPane: guestVisible,
        userPane: !$('lgPaneUser').hidden,
        logHidden: $('lgLog').hidden,
        days: getDays(),
        closeSize: `${Math.round(closeBox.width)}x${Math.round(closeBox.height)}`,
        calSize: `${cal.offsetWidth}x${cal.offsetHeight}`,
        ctl,
        loggedIn: isLoggedIn(),
        statusDbRows: st ? st.db_rows : 0,
        heroDate: $('heroDate').textContent,
        ringText: $('rings').innerText.replace(/\s+/g, ' ').slice(0, 60),
        size: `${window.innerWidth}x${window.innerHeight}`,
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
