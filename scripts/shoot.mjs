// 无头截图：连无窗口 serve 模式（localhost:8899），用 Edge headless + CDP 出图。
// 所有账号信息在页面脚本执行前就被替换成演示数据，截图里不会出现真实昵称/头像/ID。
//
//   node scripts/shoot.mjs
//
// 产出 docs/screenshots/01..04 png。

import { writeFileSync, mkdirSync } from 'node:fs';
import { setTimeout as sleep } from 'node:timers/promises';

const CDP = process.env.CDP_PORT ? `http://127.0.0.1:${process.env.CDP_PORT}` : 'http://127.0.0.1:9222';
const SITE = 'http://127.0.0.1:8899/';
const OUT = 'docs/screenshots';

// 注入脚本：在页面任何脚本之前建立一套假绑定。
// user_id 用全 0 占位，has_avatar 关掉 —— 头像会退回应用自带的默认占位图。
const INJECT = `
(() => {
  const status = {
    version: '0.2.5',
    logged_in: true,
    user_id: '0000000000',
    region: 'cn',
    expired: false,
    syncing: false,
    last_sync: '2026-12-08T22:41:00+08:00',
    saved_at: '2026-12-08T22:41:00+08:00',
    exe_dir: 'C:\\\\Apps\\\\MiHealthOffline',
    data_dir: 'C:\\\\Users\\\\Demo\\\\AppData\\\\Local\\\\MiHealthOffline',
    config_path: 'C:\\\\Users\\\\Demo\\\\AppData\\\\Local\\\\MiHealthOffline\\\\config\\\\sync_config.json',
    db_path: 'C:\\\\Users\\\\Demo\\\\AppData\\\\Local\\\\MiHealthOffline\\\\data\\\\health.db',
    db_rows: 2324837,
  };
  const App = {
    AppStatus: async () => status,
    GetUserProfile: async () => ({ logged_in: true, nickname: 'Demo User', has_avatar: false, avatar: '' }),
    SyncState: async () => ({ running: false, percent: 0, ok: true, last_sync: status.last_sync }),
    GetLogs: async () => [],
    FrontendReady: async () => 'ok',
    UIAutoTest: async () => false,
    CheckLoginStatus: async () => ({ status: 'none', logged_in: false }),
    StartSyncAsync: async () => ({ percent: 1 }),
    Logout: async () => null,
    GetSettings: async () => ({
      db_path: 'C:\\\\Users\\\\Demo\\\\AppData\\\\Local\\\\MiHealthOffline\\\\data\\\\health.db',
      db_size: 344002560,
      dates: 1923,
      rows: 2324837,
      version: '0.2.5',
    }),
    ListDates: async () => [],
  };
  window.go = { main: { App } };
  window.runtime = {
    EventsOn: () => {},
    EventsEmit: () => {},
    EventsOff: () => {},
    BrowserOpenURL: () => {},
  };
})();
`;

let seq = 0;
const pending = new Map();

function connect(url) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(url);
    ws.onopen = () => resolve(ws);
    ws.onerror = (e) => reject(new Error('ws error: ' + e.message));
    ws.onmessage = (ev) => {
      const msg = JSON.parse(ev.data);
      if (msg.id && pending.has(msg.id)) {
        const { ok, fail } = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) fail(new Error(msg.method + ': ' + msg.error.message));
        else ok(msg.result);
      }
    };
  });
}

function send(ws, method, params = {}) {
  const id = ++seq;
  return new Promise((ok, fail) => {
    pending.set(id, { ok, fail });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

async function evaluate(ws, expression) {
  const r = await send(ws, 'Runtime.evaluate', {
    expression,
    awaitPromise: true,
    returnByValue: true,
  });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.text);
  return r.result.value;
}

async function shot(ws, name) {
  const { data } = await send(ws, 'Page.captureScreenshot', { format: 'png' });
  const buf = Buffer.from(data, 'base64');
  mkdirSync(OUT, { recursive: true });
  writeFileSync(`${OUT}/${name}.png`, buf);
  console.log(`  ${name}.png  ${(buf.length / 1024).toFixed(0)} KB`);
  return buf.length;
}

async function main() {
  const targets = await (await fetch(`${CDP}/json/list`)).json();
  const page = targets.find((t) => t.type === 'page');
  if (!page) throw new Error('找不到浏览器页面目标');

  const ws = await connect(page.webSocketDebuggerUrl);
  await send(ws, 'Page.enable');
  await send(ws, 'Runtime.enable');
  await send(ws, 'Emulation.setDeviceMetricsOverride', {
    width: 1440, height: 900, deviceScaleFactor: 1, mobile: false,
  });
  await send(ws, 'Page.addScriptToEvaluateOnNewDocument', { source: INJECT });

  // 主题存在 localStorage 里，上一轮跑完会残留。截图前统一显式纠正，
  // 否则浅色图可能拍成深色（点一次反而切到另一边）。
  const setTheme = async (want) => {
    for (let i = 0; i < 4; i++) {
      const cur = await evaluate(ws, `document.documentElement.dataset.theme || 'light'`);
      if (cur === want) return cur;
      await evaluate(ws, `(() => { const b = document.getElementById('btnTheme'); if (b) b.click(); return true; })()`);
      await sleep(1800);   // 切主题会销毁并重建全部图表
    }
    return evaluate(ws, `document.documentElement.dataset.theme || 'light'`);
  };

  // 每次重载后都要做的准备：纠正主题 → 跳到「最新有数据的日期」→ 等图表画完
  const prepare = async (theme = 'light') => {
    await sleep(2600);
    await setTheme(theme);
    await evaluate(ws, `(() => { const b = document.getElementById('btnToday'); if (b) b.click(); return true; })()`);
    await sleep(1800);
  };

  console.log('截图开始');
  await send(ws, 'Page.navigate', { url: SITE });
  await prepare('light');

  const dateShown = await evaluate(ws, `document.getElementById('date').value`);
  const brand = await evaluate(ws, `document.querySelector('.brand span').textContent`);
  const nick = await evaluate(ws, `document.getElementById('acctTitle').textContent`);
  const rows = await evaluate(ws, `(document.querySelector('#tSport tbody')||{}).children?.length || 0`);
  console.log(`  日期=${dateShown} 品牌=${brand} 胶囊=${nick} 运动行=${rows}`);

  await shot(ws, '01-dashboard-light');

  // 指标下钻：点「步数」圆环
  await evaluate(ws, `(() => {
    const el = document.querySelector('.ring[data-metric="steps"]') || document.querySelector('.card[data-metric="steps"]');
    if (el) el.click();
    return !!el;
  })()`);
  await sleep(2200);
  await shot(ws, '03-detail-drilldown');

  // 设置中心：重载后点齿轮（此时仍是浅色）
  await send(ws, 'Page.navigate', { url: SITE });
  await prepare('light');
  await evaluate(ws, `(() => { const b = document.getElementById('btnSettings'); if (b) b.click(); return !!b; })()`);
  await sleep(2000);
  await shot(ws, '04-settings-center');

  // 深色看板：重载 → 切深色 → 回到看板
  await send(ws, 'Page.navigate', { url: SITE });
  await sleep(2600);
  await setTheme('dark');
  await evaluate(ws, `(() => { const b = document.getElementById('btnToday'); if (b) b.click(); return true; })()`);
  await sleep(2000);
  const theme = await evaluate(ws, `document.documentElement.dataset.theme || 'light'`);
  console.log(`  深色模式主题=${theme}`);
  await shot(ws, '02-dashboard-dark');

  ws.close();
  console.log('截图完成');
}

main().catch((e) => {
  console.error('截图失败:', e.message);
  process.exit(1);
});
