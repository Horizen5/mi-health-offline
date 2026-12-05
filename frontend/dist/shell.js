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
    return st.user_id ? `小米账号 ${st.user_id}` : '已登录';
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
    bar.classList.toggle('on', logged && !syncing);
    bar.classList.toggle('sync', syncing);

    const prog = $('acctProg');
    if (prog) {
      prog.hidden = !syncing;
      const fill = prog.firstElementChild;
      if (fill) fill.style.width = Math.max(2, syncPct) + '%';
    }

    $('acctTitle').textContent = nickName();
    paintAvatar();
    if (syncing) {
      $('acctSub').textContent = `正在后台同步 (${syncPct}%)…`;
    } else if (logged) {
      const id = `ID: ${st.user_id}`;
      $('acctSub').textContent = justSynced ? `${id} · 刚刚同步` : id;
    } else {
      $('acctSub').textContent = '点击登录并同步数据';
    }
    bar.title = logged
      ? `${nickName()} · ID: ${st.user_id} · 版本 v${st.version}`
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
          stopPoll();
          await refreshStatus();
          await refreshProfile();     // 刚拿到新账号，昵称头像马上补上
          renderPanes();
          setState(`已登录：账号 ${s.user_id}`, 'ok');
          logLine(`登录成功，账号 ${s.user_id}`);
          // 登录成功立刻起后台同步（文案承诺了「扫码后自动同步」就要做到）
          if (!autoSynced) {
            autoSynced = true;
            setTimeout(() => { if (isLoggedIn() && !syncing) launchSync(getDays()); }, 500);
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
    justSynced = true;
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
    if (!isLoggedIn()) {
      setState('请先扫码登录', 'err');
      return;
    }
    if (syncing) return;
    autoSynced = true;
    busy = true;
    await launchSync(getDays());
    busy = false;
  }

  /* ------------------------------------------------------------ 模态框 */

  function openModal() {
    if (window.CSelect) window.CSelect.closeAll();
    $('loginFold').hidden = false;
    refreshStatus().then(() => {
      renderPanes();
      refreshProfile();       // 昵称/头像可能是这轮启动后才拉到的
      if (syncing) {
        setState(`正在后台同步 ${syncPct}%…`, 'ok');
        return;
      }
      if (isLoggedIn()) {
        // 有同步记录就显示时间，没有就提示可以立刻拉一次
        if (!st.last_sync) setState('已登录，点击「立即同步」拉取云端数据', 'ok');
      } else {
        genQR(false);
      }
    });
  }

  function closeModal() {
    clearCountdown();          // 关闭只停倒计时，后台同步继续跑
    $('loginFold').hidden = true;
    stopPoll();
    if (syncing) renderBar();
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
      window.runtime.EventsOn('app:data-updated', () => scheduleDashRefresh());
      window.runtime.EventsOn('app:sync-progress', (s) => {
        if (!s) return;
        syncing = !!s.running;
        syncPct = s.percent || syncPct;
        renderBar();
      });
      // 昵称/头像在线刷新完成后由后端推过来
      window.runtime.EventsOn('app:profile', (p) => {
        me = p && p.logged_in ? p : null;
        paintAvatar();
        renderBar();
        renderPanes();
      });
    }
  }

  async function boot() {
    bind();
    await refreshStatus();
    await refreshProfile();   // 昵称 + 头像（后端已把本地缓存读好，首屏就有）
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
        acctText: $('acctSub').textContent,
        acctTitle: $('acctTitle').textContent,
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

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
