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
  let me = null;        // 最近一次 GetUserProfile（昵称 + 头像 data URI）
  let pollTimer = 0;    // 扫码状态轮询
  let syncPoll = 0;     // 后台同步进度轮询
  let cdTimer = 0;      // 3-2-1 自动关闭倒计时
  let busy = false;     // 同步进行中
  let syncing = false;  // Go 端后台同步是否在跑
  let syncPct = 0;      // 后台同步百分比
  let justSynced = false;
  let qrBusy = false;   // 二维码申请中（单飞，防止连点/定时器叠加重复刷新）
  let qrSeq = 0;        // 申请序号，丢弃过期回包
  let qrAt = 0;         // 本次二维码生成时间
  let autoSynced = false;

  const nowHM = () => new Date().toLocaleTimeString('zh-CN', { hour12: false });

  /* 弹窗打开时锁住背景滚动。锁计数写在 body.dataset 上，
     日历弹窗（app.js）用的是同一套约定，两边各加各的、各减各的。 */
  function lockBodyScroll(on) {
    const b = document.body;
    const n = Math.max(0, (+b.dataset.scrollLock || 0) + (on ? 1 : -1));
    b.dataset.scrollLock = n;
    b.style.overflow = n > 0 ? 'hidden' : '';
  }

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

  /* 状态行：高度恒定，只切换可见性。
     旧实现用 hidden 开关 display，文字一出现/一消失整个弹窗就长高或缩回，
     弹窗又半透明居中，于是二维码跟着上下跳。现在占位一直留着，
     空白时用 visibility 藏起来 —— 布局完全不动。 */
  function setState(text, kind) {
    const el = $('lgState');
    if (!el) return;
    const t = (text || '').trim();
    el.textContent = t;
    el.className = 'lgmsg' + (kind ? ' ' + kind : '') + (t ? ' on' : '');
    el.title = t;             // 行数被压到两行时，完整文本仍可悬停查看
  }

  function fmtTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    const p = (n) => String(n).padStart(2, '0');
    return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }

  const isLoggedIn = () => !!(st && st.logged_in);
  // 账号已过期（服务端 code=70016）：凭据还在，但不能再当「已登录」用
  const isExpired = () => !!(st && st.expired);

  const DEFAULT_AVATAR = './assets/icons/avatar_default.png';

  /* 头像优先用后端读本地 user_avatar.jpg 转出的 data URI；
     没取到就退回灰色人形轮廓，绝不用本地文件路径（WebView2 会拦）。 */
  function avatarSrc() {
    if (isLoggedIn() && me && me.has_avatar && me.avatar) return me.avatar;
    return DEFAULT_AVATAR;
  }

  function nickName() {
    if (!isLoggedIn()) return '未登录';
    if (me && me.nickname) return me.nickname;
    return st.user_id ? `账号 ${st.user_id}` : '已登录';
  }

  async function refreshProfile() {
    const app = G();
    if (!app || !app.GetUserProfile) return;
    try {
      const p = await app.GetUserProfile();
      if (p && p.logged_in) me = p;
      else if (!p || !p.logged_in) me = null;
      paintAvatar();
      renderBar();
      renderPanes();
    } catch (e) {
      console.warn('GetUserProfile 失败', e);
    }
  }

  function paintAvatar() {
    const src = avatarSrc();
    ['acctAv', 'lgAv'].forEach((id) => {
      const img = $(id);
      if (img && img.getAttribute('src') !== src) img.setAttribute('src', src);
    });
  }

  /* ------------------------------------------------------------ 账号栏 */

  function renderBar() {
    const bar = $('acctBar');
    if (!bar || !st) return;
    const logged = isLoggedIn();
    const expired = isExpired();
    bar.classList.toggle('on', logged && !syncing && !expired);
    bar.classList.toggle('sync', syncing);
    bar.classList.toggle('guest', !logged || expired);
    bar.classList.toggle('expired', expired);

    const title = $('acctTitle');
    if (title) {
      title.textContent = syncing ? `同步 ${syncPct}%` : (expired ? '已过期' : nickName());
    }
    paintAvatar();
    bar.title = syncing
      ? `${nickName()} · 正在后台同步 ${syncPct}%`
      : (expired
        ? `${nickName()} · 登录已过期，请重新扫码`
        : (logged
          ? `${nickName()} · ID: ${st.user_id}${justSynced ? ' · 刚刚同步' : ''} · 版本 v${st.version}`
          : '点击扫码登录，同步云端数据'));
  }

  async function refreshStatus() {
    const app = G();
    if (!app) return;
    try {
      st = await app.AppStatus();
      if (st && st.version) {
        const v = 'v' + st.version;
        if ($('dockVer')) $('dockVer').textContent = v;
        if ($('setVer')) $('setVer').textContent = v;
      }
      renderBar();
      renderPanes();
    } catch (e) {
      console.warn('AppStatus 失败', e);
    }
  }

  /* ------------------------------------------------------------ 形态切换 */

  function renderPanes() {
    const expired = isExpired();
    const logged = isLoggedIn() && !expired;
    const guest = $('lgPaneGuest');
    const user = $('lgPaneUser');
    if (!guest || !user) return;

    guest.hidden = logged;
    user.hidden = !logged;

    if (expired) {
      // 过期态一律走扫码视图：留着失效票据的「立即同步」按钮只会白报错
      $('lgSub').textContent = '登录已过期，请重新扫码';
      $('lgHint').textContent = '扫码后即可继续同步最新数据';
      /* 这里不再 stopPoll()：刷新状态的动作随时可能触发 renderPanes，
         一停就把正在等待扫码的轮询掐死了，手机确认后界面永远没反应。 */
      setState('账号登录已过期，请重新扫码', 'err');
      // 弹窗开着才补二维码：关着窗时不必为一张看不见的图去请求云端
      if (!$('loginFold').hidden) genQR(false);
      return;
    }

    $('lgSub').textContent = logged ? '已登录，可同步云端数据' : '扫码登录后即可同步';
    $('lgHint').textContent = logged
      ? '点击后拉取云端数据，仅保存在本机'
      : '扫码后自动同步最近 30 天健康数据';
    if (logged) {
      paintAvatar();
      $('lgUid').textContent = nickName();
      // 昵称在主行，账号 ID 常驻副行；同步进度只占状态行，别把 ID 顶掉
      $('lgUsub').textContent = `ID: ${st.user_id}`;
      stopPoll();
      if (!syncing) setState(st.last_sync ? `上次同步 ${fmtTime(st.last_sync)}` : '');
      const btn = $('lgSync');
      if (btn) {
        btn.disabled = syncing;
        btn.textContent = syncing ? `同步中 ${syncPct}%…` : '立即同步';
      }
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
          /* 换票已在后端完成，票据与 expired 标记都已翻正。
             这里只做界面收尾：不清红字的话，弹窗下方会一直挂着
             「登录已过期，请重新扫码」，跟右上角的绿点自相矛盾。 */
          await afterLogin(s.user_id, false);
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
          qrAt = 0;
          // 换票失败的真实原因（哪个阶段、HTTP 状态码、服务端 code/desc）
          // 原样打在状态行与日志里，不再糊成一句「登录已过期」
          setState(s.message || '扫码登录失败，请重试', 'err');
          logLine('扫码登录失败：' + (s.message || '未知原因'));
        } else if (s.status === 'exchanging') {
          setState(s.message || '正在换取登录态…', 'ok');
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

  /* 登录成功后的统一收尾。后端换票时已经把 a.sess / expired / 配置文件
     三处状态一次性翻正，前端这里只负责把画面切回正常态：
     收红字 → 胶囊转绿 → 收起提示条 → 关掉扫码弹窗。
     同步由后端自己起（复用刚拿到的 serviceToken），前端不再重复发请求。 */
  async function afterLogin(userId, fromEvent) {
    autoSynced = false;         // 换号或下次过期重登还能再自动同步
    qrAt = 0;                   // 这张二维码已经用过（已确认），下次必须重新申请
    hideToast();
    stopPoll();
    clearCountdown();
    await refreshStatus();      // 读到的是后端最新的内存态（expired 已为 false）
    await refreshProfile();     // 昵称头像马上补上
    renderBar();
    renderPanes();
    closeModal();
    const name = userId || (st && st.user_id) || '';
    setState(name ? `已登录：账号 ${name}` : '登录成功', 'ok');
    logLine(`登录成功，账号 ${name || '-'}`);
    if (fromEvent) showToast('登录成功，正在同步最新数据');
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
    /* 刷新中只改按钮自己的文字和可用态。按钮宽高由 CSS 写死，
       下方状态行是恒定高度，所以整个弹窗的几何完全不动。 */
    if (btn) {
      btn.disabled = true;
      btn.textContent = '刷新中…';
    }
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
      img.hidden = true;
      $('lgQRph').hidden = false;
      $('lgQRph').textContent = '生成失败，请重试';
    } finally {
      if (seq === qrSeq) {
        qrBusy = false;
        if (btn) {
          btn.disabled = false;
          btn.textContent = '刷新二维码';
        }
      }
    }
  }

  /* ------------------------------------------------------------ 同步 */

  function getDays() {
    const on = document.querySelector('#lgDays button.on');
    const v = on ? Number(on.dataset.v) : 0;   // 0 = 增量同步（默认）
    return Number.isFinite(v) ? v : 0;
  }

  function setDays(v) {
    document.querySelectorAll('#lgDays button').forEach((b) => {
      b.classList.toggle('on', Number(b.dataset.v) === Number(v));
    });
  }

  function stopSyncPoll() {
    if (syncPoll) {
      clearInterval(syncPoll);
      syncPoll = 0;
    }
  }

  function clearCountdown() {
    if (cdTimer) {
      clearInterval(cdTimer);
      cdTimer = 0;
    }
  }

  /* 3-2-1：同步一启动就开始倒数，到 0 自动关窗，同步在 Go 后台继续跑。
     用户随时点右上角 × 也能立刻关，二者互不干扰。 */
  function startCountdown() {
    clearCountdown();
    let n = 3;
    const paint = () => {
      const line = `同步已启动，${n} 秒后自动关闭 (${n}s)…`;
      setState(line, 'ok');
      const btn = $('lgSync');
      if (btn) btn.textContent = line;
    };
    paint();
    cdTimer = setInterval(() => {
      n -= 1;
      if (n > 0) {
        paint();
        return;
      }
      clearCountdown();
      closeModal();
    }, 1000);
  }

  /* 看板刷新：data-updated 事件和轮询结束会几乎同时到达，
     合并成一次 300ms 防抖，避免同一批图表接口被连请求两遍。 */
  let dashRefreshTimer = 0;
  function scheduleDashRefresh() {
    if (dashRefreshTimer) clearTimeout(dashRefreshTimer);
    dashRefreshTimer = setTimeout(async () => {
      dashRefreshTimer = 0;
      const dash = window.__dash;
      if (!dash) return;
      try {
        if (dash.refreshAll) await dash.refreshAll();
        else if (dash.reload) await dash.reload();
      } catch (e) { /* 刷新失败不影响同步结果 */ }
    }, 300);
  }

  /* 后台进度：弹窗关掉以后，左下角胶囊继续显示「正在后台同步 xx%」。
     ---- 只在「真的在同步」时存在定时器 ----
     同步一结束（running=false）立刻 clearInterval，静止状态下后台零 IPC；
     窗口被最小化/切到后台时暂停查询（visibilitychange 里恢复），
     避免隐藏窗口还在每 600ms 敲一次后端。 */
  function watchSync(seed) {
    syncing = true;
    syncPct = Math.max(syncPct, (seed && seed.percent) || 1);
    renderBar();
    stopSyncPoll();
    const app = G();
    if (!app) return;

    const tick = async () => {
      if (!syncing) { stopSyncPoll(); return; }   // 兜底：状态已结束就别再发 IPC
      if (document.hidden) return;                // 窗口不可见，本轮跳过
      let s;
      try {
        s = await app.SyncState();
      } catch (e) {
        return;
      }
      if (!s) return;
      syncPct = Math.max(0, Math.min(100, s.percent || 0));
      syncing = !!s.running;
      renderBar();
      if (syncing && !$('loginFold').hidden && cdTimer) {
        // 倒计时期间状态行让位给倒计时，进度只留在左下角胶囊与按钮上
        const btn = $('lgSync');
        if (btn) btn.textContent = `同步中 ${syncPct}%…`;
      }
      if (syncing) return;
      stopSyncPoll();                             // 结束即销毁定时器
      await finishSync(s);
    };
    syncPoll = setInterval(tick, 600);

    /* 从后台切回前台时补一次，避免这段时间的进度跳跃 */
    if (!watchSync.bound) {
      watchSync.bound = true;
      document.addEventListener('visibilitychange', () => {
        if (!document.hidden && syncing && G()) tick();
      });
    }
  }

  async function finishSync(s) {
    syncing = false;
    syncPct = 100;
    stopSyncPoll();          // 收尾再清一次，任何分支都不留定时器
    justSynced = !s || s.ok !== false;
    if (s && s.err) {
      setState('同步失败：' + s.err, 'err');
      logLine('同步失败：' + s.err);
    } else if (s && s.truncated && s.truncated.length) {
      const who = s.truncated.join('、');
      setState(`同步完成，但${who}触发翻页上限，最新一段可能没拉全`, 'err');
      logLine(`警告：${who} 触发单次请求翻页上限，本轮数据不完整`);
    } else {
      logLine('后台同步完成，正在刷新看板');
    }
    await refreshStatus();
    renderBar();
    if (s && !s.err) {
      const btn = $('lgSync');
      if (btn) { btn.disabled = false; btn.textContent = '立即同步'; }
      if ($('loginFold').hidden) {
        // 关窗状态：等看板刷完再让「刚刚同步」停留一会儿
      }
    }
    const dash = window.__dash;
    if (dash && (dash.refreshAll || dash.reload)) scheduleDashRefresh();
    if (s && !s.err) justSynced = true;
    renderBar();
  }

  /* 点「立即同步」/ 扫码登录成功后：立刻起后台任务 + 倒计时，界面马上给反馈 */
  async function launchSync(days) {
    const app = G();
    if (!app || syncing) return;
    const btn = $('lgSync');
    if (btn) btn.disabled = true;
    setState('正在启动同步…', 'ok');
    logLine(days > 0 ? `开始同步（最近 ${days} 天）` : '开始增量同步（本地最新数据之后的新记录）');
    try {
      const seed = await app.StartSyncAsync(days);
      watchSync(seed);
      startCountdown();
    } catch (e) {
      syncing = false;
      if (btn) { btn.disabled = false; btn.textContent = '立即同步'; }
      setState('启动同步失败：' + e, 'err');
      logLine('启动同步失败：' + e);
    }
  }

  async function doSync() {
    if (isExpired()) {
      // 过期态不发无效请求：直接切回扫码视图（弹窗没开就先开出来）
      setState('账号登录已过期，请重新扫码', 'err');
      logLine('账号已过期，「立即同步」改为重新扫码');
      renderPanes();
      if ($('loginFold').hidden) openModal();
      else genQR(true);
      return;
    }
    if (!isLoggedIn()) {
      setState('请先扫码登录', 'err');
      return;
    }
    if (syncing || busy) return;
    autoSynced = true;
    busy = true;
    await launchSync(getDays());
    busy = false;
  }

  /* ------------------------------------------------------------ 模态框 */

  function openModal() {
    if (window.CSelect) window.CSelect.closeAll();
    if (!$('loginFold').hidden) return;
    $('loginFold').hidden = false;
    lockBodyScroll(true);
    refreshStatus().then(() => {
      renderPanes();
      refreshProfile();       // 昵称/头像可能是这轮启动后才拉到的
      if (syncing) {
        setState(`正在后台同步 ${syncPct}%…`, 'ok');
        return;
      }
      if (isLoggedIn() && !isExpired()) {
        // 有同步记录就显示时间，没有就提示可以立刻拉一次
        if (!st.last_sync) setState('已登录，点击「立即同步」拉取云端数据', 'ok');
      } else {
        genQR(false);
      }
    });
  }

  function closeModal() {
    if ($('loginFold').hidden) return;
    clearCountdown();          // 关闭只停倒计时，后台同步继续跑
    $('loginFold').hidden = true;
    lockBodyScroll(false);
    stopPoll();
    if (syncing) renderBar();
  }

  /* ------------------------------------------------------------ 顶栏提示条 */

  /* 顶栏下方的非阻塞提示条：账号过期、自动同步完成都用它。
     8 秒没动就自动收起，期间点过按钮会重新计时；不阻挡看板浏览。 */
  let toastTimer = 0;
  function showToast(msg, actionText) {
    const box = $('authToast');
    if (!box) return;
    const msgEl = $('authToastMsg');
    const act = $('authToastAct');
    if (msgEl) msgEl.textContent = msg || '';
    if (act) {
      act.hidden = !actionText;
      act.textContent = actionText || '';
    }
    box.hidden = false;
    requestAnimationFrame(() => box.classList.add('on'));
    armToast();
    logLine(msg);
  }

  function armToast() {
    clearTimeout(toastTimer);
    toastTimer = setTimeout(hideToast, 8000);
  }

  function hideToast() {
    const box = $('authToast');
    if (!box || box.hidden) return;
    clearTimeout(toastTimer);
    box.classList.remove('on');
    setTimeout(() => { if (!box.classList.contains('on')) box.hidden = true; }, 220);
  }

  /* ------------------------------------------------------------ 初始化 */

  function bind() {
    bindSettings();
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

    // 顶栏提示条：关闭按钮收起；「重新扫码」直接开扫码弹窗
    const toastBox = $('authToast');
    if (toastBox) {
      toastBox.addEventListener('mouseenter', armToast);
      toastBox.addEventListener('click', armToast);
    }
    $('authToastClose').addEventListener('click', hideToast);
    $('authToastAct').addEventListener('click', () => {
      hideToast();
      openModal();
      genQR(true);
    });

    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !$('loginFold').hidden) closeModal();
    });

    if (window.runtime && window.runtime.EventsOn) {
      window.runtime.EventsOn('app:log', (e) => {
        if (e && e.text) logLine(e.text);
      });
      window.runtime.EventsOn('app:data-updated', () => scheduleDashRefresh());
      window.runtime.EventsOn('app:sync-progress', (s) => {
        if (!s) return;
        syncing = !!s.running;
        syncPct = s.percent || syncPct;
        renderBar();
      });
      // 同步结束：启动自动同步不是用户点起来的，没有轮询兜底，
      // 只能靠这个事件把胶囊上的「同步中」收掉，否则会一直卡在 100%。
      window.runtime.EventsOn('app:sync-done', (s) => {
        if (!s) return;
        syncing = false;
        syncPct = 100;
        if (s.ok === false && s.stage) {
          logLine('后台同步结束：' + s.stage);
        }
        stopSyncPoll();
        renderBar();
        refreshStatus();
      });
      // 昵称/头像在线刷新完成后由后端推过来
      window.runtime.EventsOn('app:profile', (p) => {
        me = p && p.logged_in ? p : null;
        paintAvatar();
        renderBar();
        renderPanes();
      });
      // 账号已过期：状态点切橙红 + 顶栏下方弹非阻塞提示条
      window.runtime.EventsOn('app:auth-expired', (e) => {
        autoSynced = false;     // 过期后重新扫码成功，还要能再自动同步一次
        refreshStatus().then(() => { renderBar(); renderPanes(); });
        showToast((e && e.message) || '账号登录已过期，无法拉取最新数据', '重新扫码');
      });
      /* 后端换票成功：胶囊转绿、红字与提示条收掉、扫码弹窗自动关闭。
         这条事件是「扫码显示成功但界面还挂着过期」那个问题的正解 ——
         前端只看事件，不再自己猜什么时候该刷新。 */
      window.runtime.EventsOn('app:auth-ok', (e) => {
        afterLogin((e && e.user_id) || '', true);
      });
      // 自动同步收尾：只有真的写进新记录才提示
      window.runtime.EventsOn('app:auto-sync', (e) => {
        const who = (e && e.reason) || '启动';
        if (!e || !e.updated) {
          logLine('自动同步没有新数据，界面保持原样');
          if (who === '登录成功') showToast('登录成功，本地已是最新数据');
          return;
        }
        showToast(who === '登录成功'
          ? `登录成功，已自动同步 ${e.records} 条新记录`
          : '已自动同步最新数据');
      });
    }
  }

  async function boot() {
    bind();
    await refreshStatus();
    await refreshProfile();   // 昵称 + 头像（后端已把本地缓存读好，首屏就有）
    // 后端在窗口加载前就发过过期事件的话这里会漏掉，用状态补一次
    if (isExpired()) {
      showToast('账号登录已过期，无法拉取最新数据', '重新扫码');
    }
    if (!G()) {
      setState('后端尚未就绪，登录与同步暂不可用', 'err');
      logLine('未检测到 Wails 绑定，登录/同步不可用');
    }

    // 上次会话如果在同步中被关掉，这里接着显示进度，而不是假装什么都没发生
    try {
      const app = G();
      if (app) {
        const s = await app.SyncState();
        if (s && s.running) {
          syncPct = s.percent || 1;
          watchSync(s);
        }
      }
    } catch (e) { /* 旧版没有该接口时忽略 */ }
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

      // 自定义下拉 / 月亮图标的光学居中 / 顶部日期
      const csWrap = document.querySelector('.ctl > .cs');
      const csBtn = csWrap && csWrap.querySelector('.csbtn');
      const csMenu = csWrap && csWrap.querySelector('.csmenu');
      const dateLab = csBtn ? csBtn.querySelector('.cslab').textContent.trim() : '';
      const moon = document.querySelector('.themebtn .ic-moon');
      const tb = $('btnTheme').getBoundingClientRect();
      const mb = moon ? moon.getBoundingClientRect() : { left: 0, top: 0, width: 0, height: 0 };
      const moonOff = {
        dx: Math.round((mb.left + mb.width / 2 - (tb.left + tb.width / 2)) * 10) / 10,
        dy: Math.round((mb.top + mb.height / 2 - (tb.top + tb.height / 2)) * 10) / 10,
        size: `${Math.round(mb.width)}x${Math.round(mb.height)}`,
      };
      const csStyle = csMenu ? getComputedStyle(csMenu) : null;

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
        ctlTags: [...document.querySelectorAll('.ctl > *')].map((n) => n.tagName.toLowerCase()),
        customSelect: !!csBtn,
        csMenuRadius: csStyle ? csStyle.borderRadius : '',
        dateLabel: dateLab,
        dateIs1970: /1970/.test(dateLab),
        moonOff,
        themeStrokeWidth: moon ? getComputedStyle(moon).strokeWidth : '',
        loggedIn: isLoggedIn(),
        syncing,
        syncPct,
        acctText: $('acctTitle') ? $('acctTitle').textContent : '',
        acctTitle: $('acctTitle') ? $('acctTitle').textContent : '',
        acctAvatar: (() => {
          const i = $('acctAv');
          if (!i) return null;
          return {
            w: i.offsetWidth, h: i.offsetHeight,
            dataUri: (i.getAttribute('src') || '').startsWith('data:'),
            radius: getComputedStyle(i.parentElement).borderRadius,
            nat: i.naturalWidth,
          };
        })(),
        profileNick: me ? me.nickname : '',
        profileAvatarBytes: me && me.avatar ? me.avatar.length : 0,
        statusDbRows: st ? st.db_rows : 0,
        heroDate: $('heroDate').textContent,
        ringText: $('rings').innerText.replace(/\s+/g, ' ').slice(0, 60),
        size: `${window.innerWidth}x${window.innerHeight}`,
      }));
    } catch (e) {
      logLine('自检异常：' + e);
    }
  }


  /* ------------------------------------------------------------ 设置中心 */

  const SET_VERSION = '0.2.6';

  function setMsg(text, kind) {
    const el = $('setMsg');
    if (!el) return;
    el.hidden = !text;
    el.textContent = text || '';
    el.className = 'setmsg' + (kind ? ' ' + kind : '');
  }

  function sizeTxt(bytes) {
    if (!bytes) return '—';
    const mb = bytes / 1024 / 1024;
    return mb >= 1024 ? (mb / 1024).toFixed(2) + ' GB' : mb.toFixed(1) + ' MB';
  }

  function ymdLocal(d) {
    const p = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
  }

  function setRangeQuick(q) {
    const to = new Date();
    const from = new Date();
    if (q === '7') from.setDate(to.getDate() - 6);
    else if (q === '30') from.setDate(to.getDate() - 29);
    else if (q === 'year') { from.setMonth(0); from.setDate(1); }
    else { from.setFullYear(2015); from.setMonth(0); from.setDate(1); }
    $('setFrom').value = ymdLocal(from);
    $('setTo').value = ymdLocal(to);
    Array.from($('setQuick').children).forEach((b) => b.classList.toggle('on', b.dataset.q === q));
  }

  async function refreshSettings() {
    const app = G();
    if (!app || !app.GetSettings) { setMsg('后端未就绪，设置暂不可用', 'err'); return; }
    try {
      const s = await app.GetSettings();
      const put = (id, txt) => { const el = $(id); if (el) el.textContent = txt; };
      put('setDbPath', s.db_path || '—');
      put('setDbSize', sizeTxt(s.db_size));
      put('setDbInfo', `${s.dates || 0} 天有记录 · ${(s.rows || 0).toLocaleString('zh-CN')} 行`);
      put('setVer', 'v' + (s.version || SET_VERSION));
      put('dockVer', 'v' + (s.version || SET_VERSION));
    } catch (e) {
      setMsg('读取设置失败：' + e, 'err');
    }
  }

  async function openSettings() {
    if (window.CSelect) window.CSelect.closeAll();
    if (!$('setFold').hidden) return;
    $('setFold').hidden = false;
    lockBodyScroll(true);
    setMsg('');
    if (!$('setFrom').value) setRangeQuick('30');
    await refreshSettings();
    bindSettingsOnce();
  }

  function closeSettings() {
    if ($('setFold').hidden) return;
    $('setFold').hidden = true;
    lockBodyScroll(false);
  }

  /* 一次性动作按钮：执行期间禁用，避免连点重复复制几百 MB */
  async function withBusy(btn, label, fn) {
    const app = G();
    if (!app) { setMsg('后端未就绪', 'err'); return; }
    const old = btn.textContent;
    btn.disabled = true;
    btn.textContent = label;
    try {
      const res = await fn(app);
      return res;
    } catch (e) {
      setMsg(String(e && e.message ? e.message : e), 'err');
      return null;
    } finally {
      btn.disabled = false;
      btn.textContent = old;
    }
  }

  let settingsBound = false;
  function bindSettingsOnce() {
    if (settingsBound) return;
    settingsBound = true;

    ['setOpenDir', 'setChangeDir', 'setBackup', 'setImport', 'exCsv', 'exMd', 'exJson'].forEach((id) => {
      const el = $(id);
      if (el) el.addEventListener('click', onSettingsAction);
    });

    $('setQuick').addEventListener('click', (e) => {
      const b = e.target.closest('button[data-q]');
      if (b) setRangeQuick(b.dataset.q);
    });
  }

  async function onSettingsAction(e) {
    const id = e.currentTarget.id;

    if (id === 'setOpenDir') {
      await withBusy(e.currentTarget, '打开中…', (app) => app.OpenDBDir());
      return;
    }

    if (id === 'setChangeDir') {
      setMsg('选择新目录后会把 health.db 整库复制过去并校验行数…');
      const res = await withBusy(e.currentTarget, '迁移中…', (app) => app.ChangeDBDir());
      if (!res || !res.moved) {
        setMsg('已取消或目录未变化，保留当前库位置');
        return;
      }
      await refreshSettings();
      setMsg(`数据库已迁到 ${res.db_path}，共 ${res.dates || 0} 天`, 'ok');
      if (window.__dash) window.__dash.refreshAll();
      return;
    }

    if (id === 'setBackup') {
      const res = await withBusy(e.currentTarget, '备份中…', (app) => app.ExportBackup());
      if (!res) return;
      setMsg(`备份完成：${res.path}（${sizeTxt(res.bytes)}）`, 'ok');
      return;
    }

    if (id === 'setImport') {
      setMsg('合并会按日期与时间戳去重，只补空缺，不会覆盖已有记录…');
      const res = await withBusy(e.currentTarget, '合并中…', (app) => app.ImportDatabase());
      if (!res) return;
      const ins = res.inserted || {};
      const total = res.total || 0;
      setMsg(`合并完成：新增 ${total} 条（日汇总 ${ins.daily_summary || 0} / 采样 ${ins.vital_samples || 0} / 睡眠 ${ins.sleep_stages || 0} / 运动 ${ins.workout_records || 0}），现共 ${res.days || 0} 天`, 'ok');
      await refreshSettings();
      if (window.__dash) window.__dash.refreshAll();
      return;
    }

    // 三种导出
    const fmt = id === 'exCsv' ? 'csv' : (id === 'exMd' ? 'md' : 'json');
    const from = $('setFrom').value;
    const to = $('setTo').value;
    if (!from || !to) { setMsg('请先选开始与结束日期', 'err'); return; }
    const label = { csv: '打包中…', md: '生成中…', json: '导出中…' }[fmt];
    const res = await withBusy(e.currentTarget, label, (app) => app.ExportRangeData(from, to, fmt));
    if (!res) return;
    const bits = [`已导出 ${res.format.toUpperCase()}：${res.path}`, sizeTxt(res.bytes), `${res.days} 天`];
    if (res.note) bits.push(res.note);
    setMsg(bits.join(' · '), 'ok');
  }

  function bindSettings() {
    const gear = $('btnSettings');
    if (gear) gear.addEventListener('click', openSettings);
    const close = $('setClose');
    if (close) close.addEventListener('click', closeSettings);
    $('setFold').addEventListener('mousedown', (e) => {
      if (!e.target.closest('.setbox')) closeSettings();
    });
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !$('setFold').hidden) closeSettings();
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
