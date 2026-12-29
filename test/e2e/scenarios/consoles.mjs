// Embedded consoles against the stand-in for RabbitMQ's (internal/live/livetest/consoles): what a user
// does around a console leaves it as it is, and what goes wrong behind it is put right in place.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';
import { followFrames } from '../frames.mjs';

const ORDERS = { id: 'mq/orders-mq', pod: 'mq/orders-mq-server-0:15672', user: 'default_user_orders' };
const BILLING = { id: 'billing/billing-mq', pod: 'billing/billing-mq-server-0:15672', user: 'billing' };
const PLACE = '#/queues/%2F/orders';
const TYPED = 'half-written message';

async function run(page, { url, apiUrl, stack }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[consoles] ${text}`);
  const step = async (label, check) => { try { const before = failures.length; await check(); if (failures.length === before) done.push(label); } catch (error) { fail(`${label}: ${error.message}`); } };
  const frames = await followFrames(page);
  const { click, find, until } = drive(page);

  // ---- The page around the console ----
  const status = () => page.eval(`document.querySelector('.console-status')?.textContent || ''`);
  const says = (text, what = text, timeout = 15000) => until(status, now => now.includes(text), { timeout }).then(now => { if (!now.includes(text)) throw new Error(`the bar says "${now}", not "${what}"`); });
  // Every text the bar shows from here on, so a message that comes and goes is not missed.
  const listen = () => page.eval(`(() => { window.__said = []; new MutationObserver(() => { const text = document.querySelector('.console-status')?.textContent; if (text && text !== window.__said.at(-1)) window.__said.push(text); }).observe(document.body, { subtree: true, childList: true, characterData: true }); })()`);
  const said = () => page.eval('window.__said.splice(0)');
  const pick = async instance => { await page.eval(`(() => { const s = document.querySelector('.console-bar select'); s.value = ${JSON.stringify(instance.id)}; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); };
  const namespace = async value => { await page.waitForFunction(`[...document.querySelector('#namespace').options].some(o => o.value === ${JSON.stringify(value)})`); await page.eval(`(() => { const s = document.querySelector('#namespace'); s.value = ${JSON.stringify(value)}; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); };
  const sidebar = label => click('#navigation .nav-item', label);
  const tab = async title => page.click(`${await find('#tabbar .tab-title', title)}`);
  // The console on screen: its origin, and whether it can be seen.
  const shown = () => page.eval(`(() => { const f = document.querySelector('.console-box.front iframe'); const r = f?.getBoundingClientRect(); return f ? { origin: new URL(f.src).origin, visible: getComputedStyle(f).visibility === 'visible' && r.width > 300 && r.height > 200, x: r.left, y: r.top } : null; })()`);

  // ---- The console itself ----
  let origin = '';
  const inside = (js, options) => frames.waitIn(origin, js, options);
  const work = async () => {
    await frames.evalIn(origin, `(location.hash = ${JSON.stringify(PLACE)}, true)`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
    // Typed with real keys, as the page can tell the difference.
    const at = await frames.evalIn(origin, `(() => { const r = document.querySelector('textarea').getBoundingClientRect(); return { x: r.left + 20, y: r.top + 10 }; })()`);
    const frame = await shown();
    await page.mouse(frame.x + at.x, frame.y + at.y);
    await page.type(null, TYPED);
    await frames.evalIn(origin, `(scrollTo(0, 420), window.__mark = 'mine', true)`);
    await sleep(200);
  };
  const progress = () => frames.evalIn(origin, `JSON.stringify({ same: window.__mark === 'mine', place: location.hash, typed: document.querySelector('textarea')?.value, scroll: Math.round(scrollY) })`);
  const KEPT = JSON.stringify({ same: true, place: PLACE, typed: TYPED, scroll: 420 });
  const kept = async what => { const now = await progress(); if (now !== KEPT) fail(`${what}: the console is not as it was left: ${now}`); };
  const messages = () => frames.evalIn(origin, `document.querySelector('#main .updatable')?.textContent || ''`);

  // ---- What reached the pods ----
  const requests = async (instance, after) => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=${after}`)).json()).items.filter(i => i.path.startsWith(`/_fakeapi/pods/${instance.pod}`)).map(i => `${i.method} ${i.path.slice(`/_fakeapi/pods/${instance.pod}`.length)}`);
  const mark = async () => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=999999999`)).json()).next;
  const fault = async query => { const res = await fetch(`${apiUrl}/_fakeapi/faults?${query}`, { method: 'POST' }); if (!res.ok) throw new Error(`fault ${query}: HTTP ${res.status}`); };
  const start = await mark();

  await listen();
  await step('two consoles sign in, one of them before its page listens', async () => {
    await sidebar('RabbitMQ');
    await says(`Signed in as ${BILLING.user}`, undefined, 30000);
    await pick(ORDERS);
    await says(`Signed in as ${ORDERS.user}`);
    origin = (await shown()).origin;
  });

  await step('another view, another tab, a namespace and Refresh leave the console as it is', async () => {
    await work();
    await said();
    const n = await mark(); const documents = frames.addresses().length;
    const back = async (what, go) => {
      await go();
      const seen = await shown();
      if (!seen?.visible || seen.origin !== origin) { fail(`${what}: the console is not on screen: ${JSON.stringify(seen)}`); return; }
      await kept(what);
    };
    // At once: seen in the same moment as the click, before anything can have been asked for.
    const atOnce = async selector => page.eval(`(() => { document.querySelector(${JSON.stringify(selector)}).click(); const f = document.querySelector('.console-box.front iframe'); return { visible: Boolean(f) && getComputedStyle(f).visibility === 'visible', loading: Boolean(document.querySelector('#main .loading')) }; })()`);
    await back('another view and back', async () => {
      await sidebar('Nodes'); await page.waitForFunction(`document.querySelectorAll('#main tbody tr').length > 0`); await sleep(500);
      const seen = await atOnce(await find('#navigation .nav-item', 'RabbitMQ'));
      if (!seen.visible || seen.loading) fail(`back on the view the console is not there at once: ${JSON.stringify(seen)}`);
    });
    await back('another tab and back', async () => { await tab('Overview'); await sleep(1500); await tab('RabbitMQ'); await sleep(300); });
    await back('its namespace', async () => { await namespace('mq'); await sleep(600); if (await page.count('.console-bar select')) fail('a namespace does not filter the instances'); });
    await back('all namespaces again', async () => { await namespace('*'); await sleep(600); });
    await back('Refresh in the top bar', async () => { await page.click('#refresh'); await sleep(600); });
    await back('Refresh in the bar', async () => { await page.click('.console-bar .icon-button'); await sleep(600); });
    await back('the other instance and back', async () => {
      await namespace('billing'); await says(`Signed in as ${BILLING.user}`);
      await namespace('*'); await sleep(600);
      if ((await shown()).origin === origin) fail('the console in front does not stay in front when all namespaces are shown again');
      await pick(ORDERS); await sleep(300);
    });
    const texts = await said();
    if (texts.some(text => /Signing in|Connecting/.test(text))) fail(`the bar said ${JSON.stringify(texts)}`);
    const loads = (await requests(ORDERS, n)).filter(r => r === 'GET /');
    if (loads.length || frames.addresses().length !== documents) fail(`the console was loaded again: ${loads.length} times, ${documents} frames became ${frames.addresses().length}`);
  });

  await step('off screen it asks for nothing, and back on screen at once', async () => {
    await sidebar('Nodes'); await sleep(1200);
    const n = await mark();
    await sleep(3500);
    const asked = await requests(ORDERS, n);
    if (asked.length) fail(`off screen the console asked for ${asked.join(', ')}`);
    const before = await messages();
    await sidebar('RabbitMQ');
    const now = await until(messages, text => text !== before, { timeout: 3000 });
    if (now === before) fail('back on screen the numbers are the old ones');
    await kept('after a rest');
  });

  await step('its own reload after 200 refreshes waits until nothing is lost by it', async () => {
    await frames.evalIn(origin, '(update_counter = 200, true)');
    await sleep(1500);
    await kept('200 refreshes on screen');
    await sidebar('Nodes'); await sleep(800);
    await kept('off screen with something typed');
    await sidebar('RabbitMQ');
    // The page has other parts than before: drawn again, and not over what is typed.
    await frames.evalIn(origin, `fetch('api/consumers', { method: 'POST', body: '2', headers: { Authorization: 'Basic ' + localStorage.getItem('queues.login') } }).then(r => r.ok)`);
    await sleep(1500);
    await kept('a page whose parts changed');
    await frames.evalIn(origin, `(document.querySelector('textarea').value = '', true)`);
    await inside(`document.querySelectorAll('#main .updatable').length === 2`, { timeout: 4000, what: 'the new part of the page' });
    if (!(await frames.evalIn(origin, `window.__mark === 'mine'`))) fail('the page was loaded again for a new part of it');
    const n = await mark();
    await sidebar('Nodes');
    await until(() => requests(ORDERS, n), list => list.includes('GET /'), { timeout: 4000 });
    if (!(await requests(ORDERS, n)).includes('GET /')) fail('off screen and with nothing typed the console does not load itself again');
    await sidebar('RabbitMQ');
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
  });

  await step('Ctrl+R in Rubban: the same place, still signed in', async () => {
    await work();
    const n = await mark();
    await page.send('Page.reload'); await sleep(500);
    await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
    await listen();
    await says(`Signed in as ${ORDERS.user}`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
    if ((await shown()).origin !== origin) fail(`the console is at ${(await shown()).origin} now, not ${origin}`);
    if ((await said()).some(text => /Signing in/.test(text))) fail('the console was signed in again');
    if ((await requests(ORDERS, n)).filter(r => r === 'GET /').length !== 1) fail('the console was loaded more than once');
  });

  await step('a lost tunnel comes back under the console', async () => {
    await work();
    await said();
    const n = await mark();
    await fault('status=503&resource=pods&for=4s'); await fault('sessions=1');
    await says('Reconnecting: the tunnel to orders-mq was lost');
    const before = await messages();
    await says(`Signed in as ${ORDERS.user}`, undefined, 14000);
    const now = await until(messages, text => text !== before, { timeout: 10000 });
    if (now === before) fail('the console does not refresh again within 10 s of its tunnel');
    await kept('after the tunnel was lost');
    if ((await requests(ORDERS, n)).includes('GET /')) fail('the console was loaded again');
    const texts = await said();
    if (texts.some(text => /Signing in|refused/.test(text))) fail(`the bar said ${JSON.stringify(texts)}`);
  });

  await step('loaded without a tunnel it waits, and comes back at its place', async () => {
    await fault('status=503&resource=pods&for=15s'); await fault('sessions=1');
    await says('Reconnecting');
    await click('.console-bar button', '↻ Reload console');
    await inside(`/^Waiting for orders-mq/.test(document.body.innerText)`, { timeout: 16000, what: 'the page that waits' });
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`, { timeout: 25000, what: 'the console after the wait' });
    await says(`Signed in as ${ORDERS.user}`);
  });

  await step('a form of the console that looks like its sign-in form is left alone', async () => {
    const n = await mark();
    await frames.evalIn(origin, `(location.hash = '#/users', true)`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Users'`);
    await click('.console-bar button', '↻ Reload console');
    await sleep(500);
    await inside(`document.querySelector('#main h1')?.textContent === 'Users'`);
    await sleep(1500);
    const filled = await frames.evalIn(origin, `[...document.querySelectorAll('#main input')].map(i => i.value).join('|')`);
    if (filled !== '||Add user' || (await requests(ORDERS, n)).some(r => /^PUT/.test(r))) fail(`"Add a user" holds ${filled}`);
  });

  await step('signing out of one console leaves the other signed in, and is not undone', async () => {
    await work();
    await pick(BILLING); await says(`Signed in as ${BILLING.user}`);
    const mine = origin; origin = (await shown()).origin;
    await sleep(600); // this page listens to its buttons only a moment after it is drawn
    const at = await frames.evalIn(origin, `(() => { const r = document.querySelector('#logout input').getBoundingClientRect(); return { x: r.left + 10, y: r.top + 5 }; })()`);
    const frame = await shown();
    await page.mouse(frame.x + at.x, frame.y + at.y);
    await says('Signed out');
    await inside(`Boolean(document.querySelector('#login'))`);
    origin = mine;
    await pick(ORDERS); await sleep(1500);
    await kept('the other console signed out');
    await says(`Signed in as ${ORDERS.user}`);
    await pick(BILLING); await says('Signed out');
    await click('.console-bar button', '↻ Reload console');
    await says(`Signed in as ${BILLING.user}`);
    await pick(ORDERS);
  });

  await step('Rubban starts again: the same address and place, still signed in', async () => {
    await stack.restartRubban();
    await page.goto(url);
    await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
    await listen();
    await says(`Signed in as ${ORDERS.user}`);
    if ((await shown()).origin !== origin) fail(`the console is at ${(await shown()).origin} now, not ${origin}`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
    if ((await said()).some(text => /Signing in/.test(text))) fail('the console was signed in again');
  });

  await step('opened through localhost the console is under localhost too', async () => {
    await page.goto(url.replace('127.0.0.1', 'localhost'));
    await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
    await says(`Signed in as ${ORDERS.user}`);
    const at = (await shown()).origin;
    if (at !== origin.replace('127.0.0.1', 'localhost')) fail(`the frame is ${at}`);
    await page.goto(url);
    await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
    await says(`Signed in as ${ORDERS.user}`);
  });

  await step('Close ends the console and its port forward', async () => {
    const forwards = async () => (await (await fetch(`${url}api/forwards`, { headers: { 'X-Rubban-Token': stack.token } })).json()).items;
    const before = (await forwards()).length;
    await click('.console-bar button', '✕ Close');
    await page.waitForFunction(`document.querySelector('#main h1')?.textContent !== 'RabbitMQ'`);
    const left = await until(forwards, items => items.length === before - 1);
    if (left.length !== before - 1 || left.some(f => f.name === 'orders-mq')) fail(`port forwards after Close: ${left.map(f => f.name).join(', ')}`);
    if (await page.count('.console-box')) fail('the frame of the closed console is still there');
    if (await page.eval(`getComputedStyle(document.querySelector('#console-host')).visibility`) !== 'hidden') fail('the place of the console is still on screen');
  });

  const leaked = [...await requests(ORDERS, start), ...await requests(BILLING, start)].filter(r => /password|-mq-pass/.test(r));
  if (leaked.length) fail(`a password was in an address: ${leaked[0].replace(/password=[^&#]*/, 'password=…')}`); else done.push('no address ever held a password');
  return { failures, done };
}

export const scenarios = [{ name: 'consoles', run }];
