// The script the proxy puts into a console's page (internal/features/forwards/bridge.js), run in a
// page made of the few things it touches. How it behaves in a browser is in test/e2e/scenarios.
import test, { mock } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

const source = readFileSync(new URL('../internal/features/forwards/bridge.js', import.meta.url), 'utf8');
const RUBBAN = 'http://127.0.0.1:4000';
const ORIGIN = 'http://127.0.0.1:5000';
const FORM = { user: '#user', password: '#password', submit: '', signedIn: '#logout', failed: '#status', failedText: 'failed|invalid', script: true };
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise(resolve => setImmediate(resolve)); };

const keep = () => { const values = new Map(); return { values, getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), removeItem: key => values.delete(key) }; };

// What outlives a document: the tab's storage, the console's storage, the cookie jar, the proxy.
function world() {
  mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_800_000_000_000 });
  return { session: keep(), local: keep(), jar: [], messages: [], asked: [], login: { username: 'ann', password: 's3cret' }, alive: { ok: true, lost: -1 } };
}

// Opens one document of the console. page says what is on screen: { path, form, signedIn, status, handler }.
function open(w, page = {}, settings = {}) {
  const mine = {}; w.document = mine; // the document before it is gone, with its timers
  const listeners = { window: [], document: [] };
  const listen = where => (type, handler, options) => listeners[where].push({ type, handler, capture: options === true || options?.capture });
  const fire = (where, type, event, capture) => { for (const l of [...listeners[where]]) if (l.type === type && Boolean(l.capture) === capture && !event.stopped) l.handler(event); };
  class Event { constructor(type, init = {}) { Object.assign(this, { type, isTrusted: false, defaultPrevented: false }, init); } preventDefault() { this.defaultPrevented = true; } }
  const sent = []; // forms the browser itself sent
  const submit = event => { event.target = form; fire('window', 'submit', event, true); page.handler?.(event); fire('window', 'submit', event, false); return !event.defaultPrevented; };
  const field = value => ({ typed: value, isConnected: true, tagName: 'INPUT', get value() { return this.typed; }, set value(next) { throw new Error(`a library's setter saw ${next}`); }, dispatchEvent(event) { event.target = this; fire('document', event.type, event, true); return true; }, get form() { return form; } });
  const button = { click() { if (submit(new Event('submit', { isTrusted: true }))) sent.push({ user: user.typed, password: password.typed }); } };
  const form = { method: page.method || 'get', dispatchEvent: submit, querySelector: () => button, requestSubmit: () => button.click() };
  const user = field(''); const password = field('');
  const status = { textContent: page.status || '' };
  const logout = { contains: node => node === logout };
  const location = { ancestorOrigins: [RUBBAN], origin: ORIGIN, replaced: [], replace(to) { this.replaced.push(to); }, reload() { this.replaced.push('reload'); }, set at(path) { const url = new URL(path, ORIGIN); Object.assign(this, { pathname: url.pathname, search: url.search, hash: url.hash }); } };
  location.at = page.path || '/';
  let changed = () => {};
  class Document { get cookie() { return w.jar.map(line => line.split(';')[0]).join('; '); } set cookie(line) { w.jar.push(line); } }
  const document = Object.assign(new Document(), { currentScript: { dataset: { waiting: page.waiting } }, addEventListener: listen('document'), querySelector: selector => ({ '#user': page.form && user, '#password': page.form && password, '#logout': page.signedIn && logout, '#status': page.form && status }[selector] || page[selector] || null) });
  const parent = { postMessage: (message, origin) => { assert.equal(origin, RUBBAN); w.messages.push({ ...message }); } };
  const window = {
    parent, top: parent, document, location, Document, Event, SubmitEvent: Event, URL, JSON,
    HTMLInputElement: { prototype: Object.defineProperty({}, 'value', { set(next) { this.typed = next; } }) },
    history: { pushState(state, title, path) { location.at = path; }, replaceState(state, title, path) { location.at = path; } },
    MutationObserver: class { constructor(callback) { changed = callback; } observe() {} },
    addEventListener: listen('window'), setTimeout: (run, ms) => setTimeout(() => { if (w.document === mine) run(); }, ms), clearTimeout: timer => clearTimeout(timer), Date,
    sessionStorage: w.session, localStorage: w.local,
    fetch: async (path, options) => {
      w.asked.push(path);
      if (path === '/__rubban/alive') return { ok: w.alive.ok, json: async () => w.alive };
      assert.equal(options.headers['X-Rubban-Embed-Token'], 'tok');
      return { ok: Boolean(w.login), json: async () => w.login };
    },
  };
  window.window = window;
  vm.runInContext(`${source.trimEnd()}(${JSON.stringify({ parents: [RUBBAN], token: 'tok', cookies: 'rbn5000_', login: FORM, pageScript: '', ...settings })});`, vm.createContext(window));
  const deliver = (data, { origin = RUBBAN, from = parent } = {}) => fire('window', 'message', { source: from, origin, data }, false);
  return {
    page, window, document, location, sent, user, password, status, button, logout, deliver, fire, Event,
    connect: async (place = '', extra = {}) => { deliver({ type: 'rubban:connect', place, ...extra }); await settle(); },
    // The page changed: the browser tells the bridge, which looks a moment later.
    change: async (next = {}) => { Object.assign(page, next); changed(); mock.timers.tick(60); await settle(); },
    wait: async ms => { mock.timers.tick(ms); await settle(); },
  };
}
const types = w => w.messages.map(message => message.type.replace('rubban:', ''));
const over = t => t.after(() => mock.timers.reset());

test('a console that is still signed in is not asked to sign in, and no Secret is read', async t => {
  over(t);
  const w = world();
  w.local.setItem('__rubban.user', 'ann');
  const p = open(w, { path: '/#/queues/%2F/orders', signedIn: true });
  await p.connect('/#/queues/%2F/orders');
  assert.deepEqual(w.messages, [{ type: 'rubban:ready' }, { type: 'rubban:authenticated', user: 'ann' }, { type: 'rubban:place', place: '/#/queues/%2F/orders' }]);
  assert.deepEqual(w.asked, []);
});

test('the sign-in form is offered to the page until the page takes it, and never left to the browser', async t => {
  over(t);
  const w = world();
  const p = open(w, { form: true, status: 'Login failed' }); // the page says so before anyone tried
  await p.connect();
  assert.deepEqual(types(w), ['ready', 'login-sent']);
  assert.deepEqual([p.user.typed, p.password.typed, p.sent.length], ['ann', 's3cret', 0]);
  await p.wait(1000);
  // Pressed by hand in the meantime: the page would load with the password in its address.
  p.button.click();
  assert.equal(p.sent.length, 0);
  let taken = 0;
  p.page.handler = event => { taken++; event.preventDefault(); event.stopped = true; };
  await p.wait(200);
  assert.equal(taken, 1);
  await p.change({ form: false, signedIn: true });
  assert.deepEqual(types(w), ['ready', 'login-sent', 'authenticated', 'place']);
  assert.equal(w.messages[2].user, 'ann');
  assert.deepEqual(w.asked, ['/__rubban/login']);
});

test('a form behind the sign-in with fields of the same names is left alone', async t => {
  over(t);
  const w = world();
  const p = open(w, { path: '/#/users', form: true, signedIn: true });
  await p.connect('/#/users');
  await p.wait(60000);
  assert.deepEqual([p.user.typed, p.password.typed, p.sent.length], ['', '', 0]);
  assert.deepEqual(w.asked, []);
});

test('a refused login is said and not sent again, by this page or the next, until the user asks for it', async t => {
  over(t);
  const w = world();
  const refuse = event => { event.preventDefault(); event.stopped = true; };
  const p = open(w, { form: true, handler: refuse });
  await p.connect();
  p.status.textContent = 'Login failed';
  await p.change();
  assert.deepEqual(types(w), ['ready', 'login-sent', 'login-failed']);
  await p.wait(120000);
  const next = open(w, { form: true, handler: refuse });
  await next.connect();
  await next.wait(120000);
  assert.deepEqual(types(w), ['ready', 'login-sent', 'login-failed', 'ready', 'login-failed']);
  assert.equal(w.asked.filter(path => path === '/__rubban/login').length, 1);
  const again = open(w, { form: true, handler: refuse });
  await again.connect('', { fresh: true });
  assert.equal(types(w).at(-1), 'login-sent');
});

test('a login that never reached the console is not called refused, and is sent again when the tunnel is back', async t => {
  over(t);
  const w = world();
  const p = open(w, { form: true, handler: event => { event.preventDefault(); event.stopped = true; } });
  await p.connect();
  w.alive = { ok: false, lost: 40 };
  p.status.textContent = 'Login failed';
  await p.change();
  await p.wait(2000);
  assert.deepEqual(types(w), ['ready', 'login-sent', 'waiting']);
  w.alive = { ok: true, lost: 2100 };
  await p.wait(2000);
  assert.deepEqual(types(w), ['ready', 'login-sent', 'waiting', 'login-sent']);
  assert.equal(p.status.textContent, ''); // the old message is no answer to the new sign-in
  // A tunnel that comes and goes: not without end, and two seconds apart.
  for (let i = 0; i < 40; i++) { p.status.textContent = 'Login failed'; w.alive = { ok: true, lost: 0 }; await p.wait(500); }
  assert.equal(w.asked.filter(path => path === '/__rubban/login').length, 5);
  assert.equal(types(w).at(-1), 'login-timeout');
});

test('a posted sign-in that leads to the start page goes on to the place Rubban asked for', async t => {
  over(t);
  const w = world();
  const post = { login: { ...FORM, script: false, failed: '.alert', failedText: '' } };
  const first = open(w, { path: '/login', form: true, method: 'post' }, post);
  await first.connect('/files?path=/x');
  assert.deepEqual(first.sent, [{ user: 'ann', password: 's3cret' }]);
  const second = open(w, { path: '/admin', signedIn: true }, post);
  await second.connect('/files?path=/x');
  assert.deepEqual(second.location.replaced, ['/files?path=/x']);
  const third = open(w, { path: '/files?path=/x', signedIn: true }, post);
  await third.connect('/files?path=/x');
  assert.deepEqual(third.location.replaced, []);
  assert.deepEqual(w.messages.filter(message => message.type === 'rubban:place'), [{ type: 'rubban:place', place: '/files?path=/x' }]);
});

test('a posted sign-in that leads back to the form is a refusal, and one try', async t => {
  over(t);
  for (const failed of ['.alert', '']) {
    const w = world();
    const post = { login: { ...FORM, script: false, failed, failedText: '' } };
    const first = open(w, { path: '/login', form: true, method: 'post' }, post);
    await first.connect();
    const second = open(w, { path: '/login?error=no', form: true, method: 'post', '.alert': { textContent: 'Invalid' } }, post);
    await second.connect();
    await second.wait(120000);
    assert.deepEqual(types(w), ['ready', 'login-sent', 'ready', 'login-failed'], failed);
    assert.equal(second.sent.length, 0);
    mock.timers.reset();
  }
});

test('a session that ends soon after the sign-in is signed in again only when 30 seconds have passed', async t => {
  over(t);
  const w = world();
  const take = event => { event.preventDefault(); event.stopped = true; };
  const p = open(w, { form: true, handler: take });
  await p.connect();
  await p.change({ form: false, signedIn: true });
  await p.wait(10000);
  const next = open(w, { form: true, handler: take });
  await next.connect();
  await next.wait(15000);
  assert.deepEqual([w.asked.length, types(w).at(-1)], [1, 'signed-out']);
  await next.wait(6000);
  assert.deepEqual([w.asked.length, types(w).at(-1)], [2, 'login-sent']);
});

test('a page that can never stay signed in is given up after three tries', async t => {
  over(t);
  const w = world();
  for (let i = 0; i < 6; i++) {
    const p = open(w, { form: true, handler: event => { event.preventDefault(); event.stopped = true; } });
    await p.connect();
    await p.wait(31000);
  }
  assert.equal(w.asked.filter(path => path === '/__rubban/login').length, 3);
  assert.equal(types(w).at(-1), 'login-timeout');
});

test('whoever signs out by hand stays signed out, and a login typed by hand is not judged', async t => {
  over(t);
  const w = world();
  const p = open(w, { signedIn: true });
  await p.connect();
  await p.wait(60000);
  p.fire('window', 'click', new p.Event('click', { isTrusted: true, target: p.logout }), true);
  const out = open(w, { form: true });
  await out.connect();
  await out.wait(120000);
  assert.deepEqual(types(w), ['ready', 'authenticated', 'place', 'ready', 'signed-out']);
  assert.deepEqual(w.asked, []);
  // The user signs in as someone else.
  out.user.typed = 'bob';
  out.page.handler = event => { event.preventDefault(); event.stopped = true; };
  out.button.click();
  await out.change({ form: false, signedIn: true });
  assert.deepEqual(w.messages.at(-2), { type: 'rubban:authenticated', user: 'bob' });
});

test('a page that is neither signed in nor asks for it is said after a while, and is signed in when it shows so', async t => {
  over(t);
  const w = world();
  const p = open(w, {});
  await p.connect();
  await p.wait(19000);
  assert.deepEqual(types(w), ['ready']);
  await p.wait(2000);
  await p.wait(60000);
  assert.deepEqual(types(w), ['ready', 'login-timeout']);
  await p.change({ signedIn: true });
  assert.deepEqual(types(w), ['ready', 'login-timeout', 'authenticated', 'place']);
});

test('a login that could not be read is said once and nothing is filled in', async t => {
  over(t);
  const w = world();
  w.login = null;
  const p = open(w, { form: true });
  await p.connect();
  await p.wait(120000);
  assert.deepEqual(types(w), ['ready', 'credentials-unavailable']);
  assert.equal(p.password.typed, '');
});

test('the page that stands in for a console without a tunnel asks every two seconds and loads the console when it is back', async t => {
  over(t);
  for (const [waiting, went] of [['reload', 'reload'], ['load', '/login?x=1']]) {
    const w = world();
    w.alive = { ok: false, lost: 5 };
    const p = open(w, { path: '/login?x=1#a', waiting, form: true });
    await p.connect();
    await p.wait(2000);
    await p.wait(1999);
    assert.deepEqual([types(w), w.asked], [['waiting'], ['/__rubban/alive']]);
    await p.wait(1);
    assert.deepEqual([w.asked.length, p.location.replaced], [2, []]);
    w.alive = { ok: true, lost: 2000 };
    await p.wait(2000);
    assert.deepEqual(p.location.replaced, [went]);
    mock.timers.reset();
  }
});

test('only the Rubban window is listened to', async t => {
  over(t);
  const w = world();
  const p = open(w, { form: true });
  p.deliver({ type: 'rubban:connect' }, { origin: 'http://127.0.0.1:6000' });
  p.deliver({ type: 'rubban:connect' }, { from: {} });
  await p.wait(1000);
  assert.deepEqual(w.asked, []);
  // Without an answer the console still signs in after a while.
  await p.wait(2500);
  assert.deepEqual(w.asked, ['/__rubban/login']);
});

test('every move inside the console is told, and an address of another host is never gone to', async t => {
  over(t);
  const w = world();
  const p = open(w, { path: '/graph' }, { login: null });
  p.fire('window', 'load', {}, false);
  p.window.history.pushState(null, '', '/alerts?state=firing');
  p.window.history.replaceState(null, '', '/alerts?state=firing');
  p.location.at = '/alerts?state=firing#top';
  p.fire('window', 'hashchange', {}, false);
  assert.deepEqual(w.messages.slice(1).map(message => message.place), ['/graph', '/alerts?state=firing', '/alerts?state=firing#top']);
  w.session.setItem('__rubban.sign-in', JSON.stringify({ at: Date.now(), state: 'sent', place: '//evil.example/x' }));
  const q = open(w, { path: '/admin', signedIn: true });
  await q.connect();
  assert.deepEqual(q.location.replaced, []);
});

test('the console sees its own cookies only, under its own names', t => {
  over(t);
  const w = world();
  w.jar.push('rbn6000_m=other', 'm=rubban', 'rbn5000_theme=auto');
  const p = open(w);
  p.document.cookie = 'm=1|2; expires=Fri, 01 Jan 2027 00:00:00 GMT; path=/; Domain=mq.example; Secure; SameSite=None';
  assert.equal(p.document.cookie, 'theme=auto; m=1|2');
  assert.equal(w.jar.at(-1), 'rbn5000_m=1|2; expires=Fri, 01 Jan 2027 00:00:00 GMT; path=/; SameSite=Lax');
});

test('RabbitMQ rests while it is off screen, and loads itself again only there and with nothing typed', async t => {
  over(t);
  const w = world();
  const calls = [];
  const start = () => {
    const p = open(w, { signedIn: true }, { pageScript: 'rabbitmq' });
    Object.assign(p.window, { update_counter: 7, full_refresh: () => calls.push('reload'), pause_auto_refresh: () => calls.push('pause'), resume_auto_refresh: () => { calls.push('resume'); p.window.reset_timer(); }, reset_timer: () => calls.push('timer'), partial_update: () => calls.push('refresh'), update: () => calls.push('draw') });
    p.fire('document', 'DOMContentLoaded', {}, false);
    return p;
  };
  const p = start();
  p.deliver({ type: 'rubban:shown', shown: false });
  p.window.reset_timer(); // a request that was under way ends
  p.deliver({ type: 'rubban:shown', shown: true });
  assert.deepEqual(calls.splice(0), ['pause', 'resume', 'timer', 'refresh']);

  // Its 200th refresh on screen: put off until it is off screen.
  p.window.full_refresh();
  assert.deepEqual([calls.length, p.window.update_counter], [0, 0]);
  p.password.typed = 'half a message';
  p.fire('document', 'input', { isTrusted: true, target: p.password }, true);
  p.deliver({ type: 'rubban:shown', shown: false });
  assert.deepEqual(calls.splice(0), ['pause']); // something is typed
  p.deliver({ type: 'rubban:shown', shown: true });
  p.password.typed = '';
  calls.splice(0);
  p.deliver({ type: 'rubban:shown', shown: false });
  assert.deepEqual(calls.splice(0), ['reload']);

  // Other parts than those on screen: drawn again in place, and left alone while something is typed.
  const q = start();
  q.page['#scratch'] = { hasChildNodes: () => true, replaceChildren() {} };
  assert.throws(() => q.window.full_refresh(), /drawn again/);
  await q.wait(1);
  assert.deepEqual(calls.splice(0), ['draw']);
  q.user.typed = 'x';
  q.fire('document', 'input', { isTrusted: true, target: q.user }, true);
  assert.throws(() => q.window.full_refresh(), /drawn again/);
  await q.wait(1);
  assert.deepEqual(calls.splice(0), []);
  // A button of the page asked for the reload.
  q.window.event = { type: 'submit' };
  q.window.full_refresh();
  assert.deepEqual(calls, ['reload']);
});
