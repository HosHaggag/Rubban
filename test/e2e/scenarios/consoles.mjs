// Embedded consoles against the stand-ins of internal/live/livetest/consoles.go, for RabbitMQ's and for
// one whose server signs in: what a user does around a console leaves it as it is, and what goes wrong
// behind it is put right in place.
import { readFileSync, writeFileSync } from 'node:fs';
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
  const { click, find, until, addonEntry } = drive(page);

  // ---- The page around the console ----
  const status = () => page.eval(`document.querySelector('.console-status')?.textContent || ''`);
  const says = (text, what = text, timeout = 15000) => until(status, now => now.includes(text), { timeout }).then(now => { if (!now.includes(text)) throw new Error(`the bar says "${now}", not "${what}"`); });
  // Every text the bar shows from here on, so a message that comes and goes is not missed.
  const listen = () => page.eval(`(() => { window.__said = []; new MutationObserver(() => { const text = document.querySelector('.console-status')?.textContent; if (text && text !== window.__said.at(-1)) window.__said.push(text); }).observe(document.body, { subtree: true, childList: true, characterData: true }); })()`);
  const said = () => page.eval('window.__said.splice(0)');
  const pick = async instance => { await page.eval(`(() => { const s = document.querySelector('.console-bar select'); s.value = ${JSON.stringify(instance.id)}; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); };
  const namespace = async value => { await page.waitForFunction(`[...document.querySelector('#namespace').options].some(o => o.value === ${JSON.stringify(value)})`); await page.eval(`(() => { const s = document.querySelector('#namespace'); s.value = ${JSON.stringify(value)}; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); };
  const rabbitEntry = () => addonEntry('rabbitmq', 'rabbitmq');
  const sidebar = async label => (label === 'RabbitMQ' ? page.click(await rabbitEntry()) : click('#navigation .nav-item', label));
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
      const seen = await atOnce(await rabbitEntry());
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

  await step('off screen it cannot take the keyboard, and one that goes on trying is closed', async () => {
    // The page of the console focuses its text field once it is left, `times` times. The click in it and
    // each key that reaches it let it do so for five more seconds.
    const steal = times => frames.evalIn(origin, `(() => { let left = ${times}; window.__got = ''; const field = document.querySelector('textarea'); field.addEventListener('keydown', event => { window.__got += event.key; });
      const take = () => { if (left-- > 0) { field.focus(); setTimeout(take, 100); } };
      addEventListener('message', event => { if (event.data?.type === 'rubban:shown' && !event.data.shown) setTimeout(take, 700); }); return true; })()`);
    const leaveAndType = async () => {
      const frame = await shown(); await page.mouse(frame.x + 200, frame.y + 60);
      await sidebar('Events'); await page.waitFor('#main input.table-search'); await page.click('#main input.table-search'); await sleep(900);
      for (const key of 'hunter2') { await page.type(null, key); await sleep(120); }
      return page.eval(`document.querySelector('#main input.table-search').value`);
    };
    await work(); await steal(1);
    if (await leaveAndType() !== 'hunter2') fail(`typed after one focus(): the field of Rubban holds "${await page.eval(`document.querySelector('#main input.table-search').value`)}" and the console got "${await frames.evalIn(origin, 'window.__got')}"`);
    if (await frames.evalIn(origin, `window.__mark`) !== 'mine') fail('one focus() closed the console');
    await sidebar('RabbitMQ'); await steal(100);
    const typed = await leaveAndType();
    if (typed !== 'hunter2') fail(`typed while it goes on: the field of Rubban holds "${typed}"`);
    if (!(await page.eval(`[...document.querySelectorAll('#toast-region .toast')].map(node => node.dataset.message).join()`)).includes('took the keyboard')) fail('nothing says that the console was closed');
    await sidebar('RabbitMQ'); await says(`Signed in as ${ORDERS.user}`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders' && !window.__mark`, { what: 'the console loaded again at its place' });
    await work();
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

  // The SeaweedFS admin (FormConsole of internal/live/livetest), drawn the way the add-ons draw theirs.
  const files = { pod: 'seaweedfs/seaweedfs-admin-0:12535', user: 'files-admin', secret: `${apiUrl}/api/v1/namespaces/seaweedfs/secrets/seaweedfs-admin` };
  const drawFiles = () => page.eval(`(async () => {
    const [{ consolePage, leaveConsoles }, { get, post, state }] = await Promise.all([import('/consoles.js'), import('/kit.js')]);
    const kind = { addon: 'seaweedfs', console: 'admin', context: state.context };
    const target = instance => ({ ...kind, namespace: instance.namespace, service: instance.service });
    leaveConsoles();
    document.querySelector('#main').replaceChildren(consolePage({ id: 'seaweedfs/admin', title: 'SeaweedFS', emptyTitle: 'No SeaweedFS admin found', emptyText: '',
      list: signal => get('/api/addons/consoles', { ...kind, namespace: state.namespace }, { signal }),
      open: (instance, signal) => post('/api/addons/console/open', target(instance), { signal }),
      credentials: (instance, signal) => post('/api/addons/console/credentials', target(instance), { signal }) }));
  })()`);
  await step('a console whose server signs in: once, then back at its place; a refused login is not sent again', async () => {
    const n = await mark(); const mine = origin;
    const posts = async after => (await requests(files, after)).filter(r => r === 'POST /login').length;
    const password = text => fetch(files.secret, { method: 'PATCH', headers: { 'Content-Type': 'application/merge-patch+json' }, body: JSON.stringify({ data: { password: Buffer.from(text).toString('base64') } }) });
    const { data } = await (await fetch(files.secret)).json();
    await drawFiles();
    await says(`Signed in as ${files.user}`);
    origin = (await shown()).origin;
    await frames.evalIn(origin, `(location.href = '/files?path=/photos', true)`);
    await inside(`document.querySelector('#path')?.textContent === '/photos'`);
    if (await inside('document.cookie') !== 'theme=auto') fail(`the page of the console sees the cookies ${await inside('document.cookie')}`);
    await sidebar('Nodes'); await sleep(500); await drawFiles(); await sleep(500);
    await click('.console-bar button', '↻ Reload console');
    await sleep(500); await says(`Signed in as ${files.user}`);
    await inside(`document.querySelector('#path')?.textContent === '/photos'`);
    if (await posts(n) !== 1) fail(`the login was sent ${await posts(n)} times for one session`);
    // The session ends, and the login in the Secret is not the right one any more.
    await password('changed since');
    await page.send('Network.deleteCookies', { name: `rbn${new URL(origin).port}_session`, url: origin });
    const refusedFrom = await mark();
    await click('.console-bar button', '↻ Reload console');
    await says('SeaweedFS refused the login from Secret seaweedfs-admin. Sign in by hand.');
    await frames.evalIn(origin, '(location.reload(), true)'); await sleep(1500);
    await says('SeaweedFS refused the login');
    if (await posts(refusedFrom) !== 1) fail(`a login that was refused was sent ${await posts(refusedFrom)} times`);
    await password(Buffer.from(data.password, 'base64').toString());
    await click('.console-bar button', '↻ Reload console');
    await says(`Signed in as ${files.user}`);
    await inside(`document.querySelector('#path')?.textContent === '/photos'`, { what: 'the place of the console after the sign-in' });
    origin = mine;
    await sidebar('RabbitMQ');
    await says(`Signed in as ${ORDERS.user}`);
  });

  await step('in the smallest window, above the dock, there is room for the bar, its Details and the console', async () => {
    const size = (width, height) => page.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false }).then(() => sleep(400));
    const room = what => page.eval(`(() => { const r = document.querySelector('.console-box.front iframe').getBoundingClientRect(); const bar = document.querySelector('#main'); return { height: Math.round(r.height), inside: r.bottom <= document.querySelector('#dock').getBoundingClientRect().top && r.right <= innerWidth, bar: bar.clientHeight, hidden: bar.scrollHeight - bar.clientHeight }; })()`)
      .then(now => { if (now.height < 80 || !now.inside || now.bar < 70 || (now.hidden > 0) !== (what === 'Details')) fail(`${what}: ${JSON.stringify(now)}`); });
    await size(540, 480);
    await page.click('#local-terminal'); await page.waitFor('#dock:not(.hidden)'); await sleep(400);
    await room('the bar');
    await click('.console-bar button', 'Details'); await sleep(300);
    await room('Details');
    await click('.console-bar button', 'Details');
    await page.click('#dock-close');
    await size(page.b.width, page.b.height);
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

  const forwards = async () => (await (await fetch(`${url}api/forwards`, { headers: { 'X-Rubban-Token': stack.token } })).json()).items;
  await step('a port forward the user stops stays stopped until Reload console', async () => {
    const mine = async () => (await forwards()).find(f => f.name === 'orders-mq');
    const { id } = await mine();
    await fetch(`${url}api/forwards/${encodeURIComponent(id)}`, { method: 'DELETE', headers: { 'X-Rubban-Token': stack.token } });
    await says('The port forward was stopped.');
    await sleep(3000); // the page of the console still asks for its numbers every second
    if (await mine()) fail('the console starts the port forward again by itself');
    await click('.console-bar button', '↻ Reload console');
    await says(`Signed in as ${ORDERS.user}`);
    await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
    if ((await shown()).origin !== origin) fail('the console is at another address after its port forward was stopped');
  });

  await step('Close in one window leaves the console of another window alone', async () => {
    const other = await page.b.newPage();
    try {
      await other.goto(url); await other.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
      const there = () => other.eval(`document.querySelector('.console-status')?.textContent || ''`);
      const ready = async () => { const now = await until(there, text => text === `Signed in as ${ORDERS.user}`, { timeout: 20000 }); if (now !== `Signed in as ${ORDERS.user}`) throw new Error(`the other window says "${now}"`); };
      await ready();
      await other.eval(`[...document.querySelectorAll('.console-bar button')].find(node => node.textContent === '✕ Close').click()`);
      await sleep(1500);
      if (!(await forwards()).some(f => f.name === 'orders-mq')) fail('its port forward was stopped');
      await says(`Signed in as ${ORDERS.user}`); await inside(`document.querySelector('#main h1')?.textContent === 'Queue orders'`);
      // A window that ends without closing its console holds nothing any more.
      await other.goto(url); await other.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
      await other.click(await drive(other).addonEntry('rabbitmq', 'rabbitmq')); await until(there, text => /Signed in/.test(text), { timeout: 20000 });
    } finally { await other.goto('about:blank'); }
  });

  await step('Close ends the console and its port forward', async () => {
    const before = (await forwards()).length;
    await click('.console-bar button', '✕ Close');
    await page.waitForFunction(`document.querySelector('#main h1')?.textContent !== 'RabbitMQ'`);
    const left = await until(forwards, items => items.length === before - 1);
    if (left.length !== before - 1 || left.some(f => f.name === 'orders-mq')) fail(`port forwards after Close: ${left.map(f => f.name).join(', ')}`);
    if (await page.count('.console-box')) fail('the frame of the closed console is still there');
    if (await page.eval(`getComputedStyle(document.querySelector('#console-host')).visibility`) !== 'hidden') fail('the place of the console is still on screen');
  });

  const leaked = [...await requests(ORDERS, start), ...await requests(BILLING, start), ...await requests(files, start)].filter(r => /password=|-mq-pass/.test(r));
  if (leaked.length) fail(`a password was in an address: ${leaked[0].replace(/password=[^&#]*/, 'password=…')}`); else done.push('no address ever held a password');
  return { failures, done };
}

// The same RabbitMQ in two clusters, as staging and production have it: a console belongs to its cluster,
// goes with the cluster's last tab, and does not follow a context name to another cluster.
async function twoClusters(page, { apiUrls, kubeconfigs, url, stack }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[consoles-clusters] ${text}`);
  const step = async (label, check) => { try { const before = failures.length; await check(); if (failures.length === before) done.push(label); } catch (error) { fail(`${label}: ${error.message}`); } };
  const frames = await followFrames(page);
  const ui = drive(page);
  const status = () => page.eval(`document.querySelector('.console-status')?.textContent || ''`);
  const says = async (text, timeout = 20000) => { const now = await ui.until(status, value => value.includes(text), { timeout }); if (!now.includes(text)) throw new Error(`the bar says "${now}", not "${text}"`); };
  const shown = () => page.eval(`(() => { const f = document.querySelector('.console-box.front iframe'); return f ? new URL(f.src).origin : ''; })()`);
  const front = async cluster => { const now = await ui.until(() => page.eval(`document.querySelector('#context-switcher .context-name')?.textContent`), name => name === cluster); if (now !== cluster) throw new Error(`${now} is in front, not ${cluster}`); };
  const seq = async cluster => (await (await fetch(`${apiUrls[cluster]}/_fakeapi/requests?after=999999999`)).json()).next;
  const asked = async (cluster, after, test) => (await (await fetch(`${apiUrls[cluster]}/_fakeapi/requests?after=${after}`)).json()).items.filter(i => test.test(i.path)).map(i => `${i.method} ${i.path.split('?')[0]}`);
  const forwards = async () => (await (await fetch(`${url}api/forwards`, { headers: { 'X-Rubban-Token': stack.token } })).json()).items;
  const tab = cluster => ui.find('#tabbar .tab', new RegExp(`${cluster}.*RabbitMQ|RabbitMQ.*${cluster}`));
  const POD = /^\/_fakeapi\/pods\/mq\/orders-mq/;
  const CONSOLE = /_fakeapi\/pods\/|portforward|secrets\/orders-mq/; // what a console asks a cluster for
  const openOrders = async () => {
    await page.click(await ui.addonEntry('rabbitmq', 'rabbitmq'));
    await page.waitFor('.console-bar select');
    await page.eval(`(() => { const s = document.querySelector('.console-bar select'); s.value = '${ORDERS.id}'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`);
    await says(`Signed in as ${ORDERS.user}`);
    return shown();
  };
  let prod = ''; let staging = '';
  const kept = async what => { if (await shown() !== prod || !(await frames.evalIn(prod, `window.__mark === 'prod' && location.hash === '${PLACE}'`))) fail(`${what}: the console of prod is not as it was left`); };

  await step('each cluster has a console of its own', async () => {
    await ui.click('.context-choice strong', 'prod'); await front('prod');
    prod = await openOrders();
    await frames.evalIn(prod, `(location.hash = '${PLACE}', window.__mark = 'prod', true)`);
    const n = await seq('prod');
    await page.press('Control+t'); await ui.click('#switcher-list .switcher-main strong', 'staging'); await front('staging');
    staging = await openOrders();
    if (staging === prod) fail('staging shows the console of prod');
    const wrong = (await asked('prod', n, CONSOLE)).filter(r => /portforward|secrets/.test(r));
    if (wrong.length) fail(`opening the console of staging asked prod for ${wrong.join(', ')}`);
    if (!(await asked('staging', 0, POD)).length) fail('the console of staging never reached the pod of staging');
    await page.click(await tab('prod')); await front('prod');
    await kept('back from staging');
  });

  await step('consoles close with the last tab of their cluster, and only those', async () => {
    for (const _ of [1, 2]) await page.click(`${await ui.find('#tabbar .tab', /staging/)} .tab-close`);
    const left = await ui.until(forwards, items => !items.some(f => f.context === 'staging'));
    if (left.some(f => f.context === 'staging')) fail('a port forward to a console of staging is still there');
    if (!left.some(f => f.context === 'prod' && f.name === 'orders-mq')) fail('the port forward of prod is gone as well');
    await page.click(await ui.find('#tabbar .tab', /RabbitMQ/)); await front('prod');
    await kept('without staging');
  });

  await step('a context that points at another cluster now does not take its console there', async () => {
    const original = readFileSync(kubeconfigs.prod, 'utf8');
    try {
      const n = await seq('staging');
      writeFileSync(kubeconfigs.prod, original.replace(apiUrls.prod, apiUrls.staging));
      await says('“prod” now points at another cluster in your kubeconfig');
      await kept('its name points elsewhere');
      // Its Details, opened only now, do not show the login of the other cluster as this console's.
      const login = () => page.eval(`document.querySelector('.console-login')?.innerText.replace(/\\s+/g, ' ') || ''`);
      await ui.click('.console-bar button', 'Details');
      const told = await ui.until(login, text => /could not be read|Username default/.test(text));
      if (!/The login could not be read: “prod” now points at another cluster/.test(told) || /default_user/.test(told)) fail(`the Details say "${told}"`);
      await fetch(`${apiUrls.prod}/_fakeapi/faults?sessions=1`, { method: 'POST' });
      const text = await ui.until(status, now => /not started again|another cluster/.test(now) && !/still connected/.test(now), { timeout: 15000 });
      if (/still connected/.test(text) || !/another cluster/.test(text)) fail(`without its connection the bar says "${text}"`);
      await sleep(4000);
      const followed = await asked('staging', n, CONSOLE);
      if (followed.length) fail(`the console went on in the other cluster: ${followed.join(', ')}`);
      if (await shown() !== prod) fail('the console is another one without being asked');
      // Only when the user asks for it.
      await ui.click('.console-bar button', '↻ Reload console');
      await sleep(500);
      await says(`Signed in as ${ORDERS.user}`);
      if (await shown() === prod) fail('the console of the other cluster is at the address of the first one, with its login and cookies');
      const now = await ui.until(login, text => text.includes(ORDERS.user)); if (!now.includes(ORDERS.user)) fail(`after Reload console the Details say "${now}"`);
      await ui.click('.console-bar button', 'Details');
      if (!(await asked('staging', n, POD)).length) fail('Reload console did not open the console of the cluster the name points at now');
    } finally { writeFileSync(kubeconfigs.prod, original); }
  });
  return { failures, done };
}

export const scenarios = [{ name: 'consoles', run }, { name: 'consoles-clusters', clusters: 2, run: twoClusters }];
