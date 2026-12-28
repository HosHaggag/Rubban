import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { createStore } from './store.js';

const PENDING = 'rubban.store.pending';
const settle = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); };

// A data folder, a browser profile and a clock, driven by the test. page() opens Rubban on them: a
// second page() is another window of the same browser, or the next start after quit(). web is what the
// browser's storage holds, raw the same as bare text.
function world({ values = {}, savedAt = 0, web = {}, raw = {}, room = Infinity, refuse = () => '' } = {}) {
  let time = 1_000_000; let timers = []; let nextId = 1;
  const copy = new Map([...Object.entries(web).map(([key, value]) => [key, JSON.stringify(value)]), ...Object.entries(raw)]);
  const w = {
    file: { values: { ...values }, savedAt }, copy, saves: [], loads: 0, warnings: [],
    answer: { load: null, save: null }, // set to a function to fail, or to a promise to hold an answer back
    get time() { return time; },
    webValue: key => (copy.has(key) ? JSON.parse(copy.get(key)) : null),
    marks: () => JSON.parse(copy.get(PENDING) || '{}'),
    quit() { timers = []; },
    async advance(ms) {
      const end = time + ms;
      for (;;) {
        await settle();
        const next = timers.filter(timer => timer.at <= end).sort((a, b) => a.at - b.at)[0];
        if (!next) break;
        timers = timers.filter(timer => timer !== next); time = Math.max(time, next.at); next.fn();
      }
      time = end; await settle();
    },
    storage: {
      get length() { return copy.size; },
      key: i => [...copy.keys()][i] ?? null,
      getItem: key => copy.get(key) ?? null,
      setItem(key, text) { if (text.length > room) throw new Error('QuotaExceededError'); copy.set(key, String(text)); },
      removeItem: key => copy.delete(key),
    },
    page() {
      return createStore({
        storage: w.storage, now: () => time, warn: text => w.warnings.push(text),
        setTimer: (fn, ms) => { timers.push({ id: nextId, fn, at: time + ms }); return nextId++; },
        clearTimer: id => { timers = timers.filter(timer => timer.id !== id); },
        load: async () => { w.loads++; const state = structuredClone(w.file); await w.answer.load?.(); return state; },
        save: async (body, { keepalive }) => {
          const { set } = JSON.parse(body);
          w.saves.push({ set, keepalive, at: time });
          await w.answer.save?.();
          const refused = {};
          for (const [key, value] of Object.entries(set)) {
            const why = refuse(key, value);
            if (why) refused[key] = why; else if (value === null) delete w.file.values[key]; else w.file.values[key] = value;
          }
          if (Object.keys(refused).length < Object.keys(set).length) w.file.savedAt = time;
          return { ok: true, savedAt: w.file.savedAt, refused };
        },
      });
    },
  };
  return w;
}
const gate = () => { let open; const promise = new Promise(resolve => { open = resolve; }); return { open, wait: () => promise }; };
const fails = (status = 0) => async () => { throw Object.assign(new Error(status ? `HTTP ${status}` : 'Failed to fetch'), { status }); };

test('a change is in memory and in the web view at once, and in the file 300 ms later in one request', async () => {
  const w = world(); const store = w.page(); await store.init();
  store.write('rubban.tabs', { active: 0, tabs: [{ context: 'prod' }] });
  store.write('rubban.sidebarCollapsed', true);
  await w.advance(200);
  store.write('rubban.dock.height', 340);
  store.write('rubban.dock.height', 360);
  assert.deepEqual(store.read('rubban.tabs', null), { active: 0, tabs: [{ context: 'prod' }] });
  assert.equal(w.webValue('rubban.dock.height'), 360);
  assert.deepEqual(Object.keys(w.marks()), ['rubban.tabs', 'rubban.sidebarCollapsed', 'rubban.dock.height'], 'marked until the file has them');
  assert.equal(w.saves.length, 0);
  await w.advance(100);
  assert.equal(w.saves.length, 1);
  assert.deepEqual(w.file.values, { 'rubban.tabs': { active: 0, tabs: [{ context: 'prod' }] }, 'rubban.sidebarCollapsed': true, 'rubban.dock.height': 360 });
  assert.equal(w.copy.has(PENDING), false, 'the answer takes the marks away');
  await w.advance(120000);
  assert.equal(w.saves.length, 1, 'nothing more to send');
});

test('a missing or damaged value reads as the fallback, and every read is a copy of its own', async () => {
  const w = world({ web: { 'rubban.problems.snoozed': { a: 1 } }, raw: { 'rubban.nav.open': '["work', 'rubban.fleet.columns': 'null' } });
  const store = w.page(); await store.init();
  assert.deepEqual(store.read('rubban.nav.open', []), []);
  assert.equal(store.read('rubban.fleet.columns', 'tabs'), 'tabs');
  assert.equal(store.read('rubban.unknown', 7), 7);
  store.read('rubban.problems.snoozed', {}).b = 2;
  assert.deepEqual(store.read('rubban.problems.snoozed', {}), { a: 1 });
  await w.advance(1000);
  assert.deepEqual(w.file.values, { 'rubban.problems.snoozed': { a: 1 } }, 'what cannot be read is not sent');
});

test('writing what is already there sends nothing', async () => {
  const w = world({ values: { 'rubban.sidebarCollapsed': true, 'rubban.nav.open': ['workloads'] }, savedAt: 5 });
  const store = w.page(); await store.init();
  store.write('rubban.sidebarCollapsed', true); store.write('rubban.nav.open', ['workloads']); store.write('rubban.fleet.columns', null); store.write('rubban.x', undefined);
  await w.advance(1000);
  assert.equal(w.saves.length, 0);
  assert.equal(w.copy.has(PENDING), false);
});

test('null deletes a choice in the web view and in the file, and it does not come back', async () => {
  const w = world({ values: { 'rubban.fleet.columns': ['prod'], 'rubban.tabs': 1 }, savedAt: 5 });
  const store = w.page(); await store.init();
  store.write('rubban.fleet.columns', null);
  assert.equal(store.read('rubban.fleet.columns', 'tabs'), 'tabs');
  await w.advance(300);
  assert.deepEqual(w.saves[0].set, { 'rubban.fleet.columns': null });
  assert.deepEqual(w.file.values, { 'rubban.tabs': 1 });
  const next = w.page(); await next.init(); await w.advance(1000);
  assert.equal(next.read('rubban.fleet.columns', 'tabs'), 'tabs');
  assert.deepEqual(w.file.values, { 'rubban.tabs': 1 });
  assert.equal(w.saves.length, 1);
});

test('a new port or browser profile starts with what the file has', async () => {
  const w = world({ values: { 'rubban.tabs': { active: 1 }, 'rubban.sidebarCollapsed': true }, savedAt: 900 });
  const store = w.page(); await store.init();
  assert.deepEqual(store.read('rubban.tabs', null), { active: 1 });
  assert.equal(w.webValue('rubban.sidebarCollapsed'), true, 'and the web view gets its copy');
  await w.advance(1000);
  assert.equal(w.saves.length, 0);
});

test('the first start with the file sends it what the web view already had, and the file wins from then on', async () => {
  const w = world({ web: { 'rubban.tabs': { active: 0 }, 'rubban.table.resource:pods': { hidden: ['node'] }, other: 1 } });
  const store = w.page(); await store.init(); await w.advance(300);
  assert.deepEqual(w.file.values, { 'rubban.tabs': { active: 0 }, 'rubban.table.resource:pods': { hidden: ['node'] } });
  w.file.values['rubban.tabs'] = { active: 3 }; w.file.savedAt = w.time + 50; // saved from another browser
  const next = w.page(); await next.init();
  assert.deepEqual(next.read('rubban.tabs', null), { active: 3 });
  assert.deepEqual(w.webValue('rubban.tabs'), { active: 3 });
  // A lost file is filled again from the web view.
  w.file = { values: {}, savedAt: 0 };
  const third = w.page(); await third.init(); await w.advance(300);
  assert.deepEqual(w.file.values['rubban.tabs'], { active: 3 });
});

test('a change the file does not have wins over it at the next start; an older one does not', async () => {
  const w = world({ values: { 'rubban.tabs': 'file', 'rubban.dock.height': 300 }, savedAt: 999_000 });
  const store = w.page(); await store.init();
  store.write('rubban.tabs', 'mine'); // and Rubban is closed before the 300 ms are over
  store.write('rubban.dock.height', null);
  w.quit();
  const next = w.page(); await next.init();
  assert.equal(next.read('rubban.tabs', null), 'mine');
  assert.equal(next.read('rubban.dock.height', null), null);
  await w.advance(300);
  assert.deepEqual(w.file.values, { 'rubban.tabs': 'mine' });
  assert.equal(w.copy.has(PENDING), false);

  next.write('rubban.tabs', 'stale'); w.quit();
  w.file.values['rubban.tabs'] = 'later, from another browser'; w.file.savedAt = w.time + 60000;
  const last = w.page(); await last.init(); await w.advance(1000);
  assert.equal(last.read('rubban.tabs', null), 'later, from another browser');
  assert.equal(w.copy.has(PENDING), false);
  assert.equal(w.saves.length, 1);
});

test('a change is newer than the file it was made on, even when the clock was set back', async () => {
  const w = world({ values: { 'rubban.tabs': 'file' }, savedAt: 9_000_000 });
  const store = w.page(); await store.init();
  store.write('rubban.tabs', 'mine');
  const next = w.page(); await next.init();
  assert.equal(next.read('rubban.tabs', null), 'mine');
});

test('when the file cannot be read the page starts at once with the web view\'s copy, and only changes are sent', async () => {
  const w = world({ values: { 'rubban.tabs': 'file', 'rubban.dock.height': 300 }, savedAt: 1, web: { 'rubban.tabs': 'web', 'rubban.promql': 'up' } });
  w.answer.load = fails(500);
  const store = w.page(); await store.init();
  assert.equal(store.read('rubban.tabs', null), 'web');
  await w.advance(1000);
  assert.equal(w.saves.length, 0, 'the copy is not sent over a file nobody read');
  store.write('rubban.dock.height', 340);
  await w.advance(300);
  assert.deepEqual(w.saves.map(save => save.set), [{ 'rubban.dock.height': 340 }]);
  assert.equal(w.file.values['rubban.tabs'], 'file');
});

test('a file that does not answer holds the page for 1.5 s; an answer after that counts for what nobody changed', async () => {
  const w = world({ values: { 'rubban.tabs': 'file', 'rubban.dock.height': 300, 'rubban.promql': 'up' }, savedAt: 999_000 });
  const answer = gate(); w.answer.load = answer.wait;
  const store = w.page(); let started = false;
  const init = store.init().then(() => { started = true; });
  await w.advance(1499); assert.equal(started, false);
  await w.advance(1); assert.equal(started, true); await init;
  assert.equal(store.read('rubban.tabs', 'none'), 'none');
  store.write('rubban.tabs', 'mine'); store.changedElsewhere('rubban.dock.height', '360');
  await w.advance(300);
  assert.equal(w.file.values['rubban.tabs'], 'mine');
  answer.open(); await w.advance(0);
  assert.equal(store.read('rubban.tabs', null), 'mine', 'saved meanwhile: the late answer is older');
  assert.equal(store.read('rubban.dock.height', null), 360, 'changed in another window meanwhile');
  assert.equal(store.read('rubban.promql', null), 'up');
});

test('a change made while a save is on its way follows it and is not taken for saved', async () => {
  const w = world(); const store = w.page(); await store.init();
  store.write('rubban.tabs', 'first');
  const answer = gate(); w.answer.save = answer.wait;
  await w.advance(300);
  store.write('rubban.tabs', 'second'); store.write('rubban.dock.height', 340);
  await w.advance(5000);
  assert.equal(w.saves.length, 1, 'one request at a time');
  w.answer.save = null; answer.open(); await w.advance(0);
  assert.equal(w.file.values['rubban.tabs'], 'first');
  // The page may be gone now: the file was saved after both changes were made, but without them.
  assert.ok(w.marks()['rubban.tabs'] > w.file.savedAt && w.marks()['rubban.dock.height'] > w.file.savedAt);
  w.quit();
  const next = w.page(); await next.init();
  assert.equal(next.read('rubban.tabs', null), 'second');
  await w.advance(300);
  assert.deepEqual(w.file.values, { 'rubban.tabs': 'second', 'rubban.dock.height': 340 });
});

test('a refused value stays in the web view, holds nothing back and is not sent again until it changes', async () => {
  const w = world({ values: { 'rubban.advisor.suppressed': 'old' }, savedAt: 5, refuse: (key, value) => (String(value).startsWith('huge') ? 'The value is larger than 256 KiB.' : '') });
  const store = w.page(); await store.init();
  store.write('rubban.advisor.suppressed', 'huge'); store.write('rubban.tabs', 1);
  await w.advance(300);
  assert.deepEqual(w.file.values, { 'rubban.advisor.suppressed': 'old', 'rubban.tabs': 1 });
  assert.deepEqual(w.warnings, ['rubban.advisor.suppressed is kept in this browser only: The value is larger than 256 KiB.']);
  store.write('rubban.tabs', 2); await w.advance(120000);
  assert.deepEqual(w.saves.map(save => Object.keys(save.set)), [['rubban.advisor.suppressed', 'rubban.tabs'], ['rubban.tabs']]);
  // The next start keeps it over the file's older one, and does not send it either.
  const next = w.page(); await next.init(); await w.advance(1000);
  assert.equal(next.read('rubban.advisor.suppressed', null), 'huge');
  next.write('rubban.tabs', 3); await w.advance(1000);
  assert.equal(w.saves.length, 3);
  next.write('rubban.advisor.suppressed', 'small'); await w.advance(300);
  assert.equal(w.file.values['rubban.advisor.suppressed'], 'small');
  assert.equal(w.copy.has(PENDING), false);
});

test('a value from before the file that it refuses is not sent at every start', async () => {
  const w = world({ web: { 'rubban.advisor.suppressed': 'huge', 'rubban.tabs': 1 }, refuse: (key, value) => (value === 'huge' ? 'too large' : '') });
  for (let start = 0; start < 3; start++) { const store = w.page(); await store.init(); await w.advance(1000); assert.equal(store.read('rubban.advisor.suppressed', null), 'huge'); }
  assert.equal(w.saves.length, 1);
  assert.deepEqual(w.file.values, { 'rubban.tabs': 1 });
});

test('a value too large for the server to read at all counts as refused', async () => {
  const w = world(); const store = w.page(); await store.init();
  w.answer.save = fails(413);
  store.write('rubban.promql', 'x'.repeat(3_000_000));
  await w.advance(300000);
  assert.equal(w.saves.length, 1);
  assert.match(w.warnings[0], /^rubban\.promql is kept in this browser only/);
});

test('a save that fails is tried again, later each time, and a new change does not wait for that', async () => {
  const w = world(); const store = w.page(); await store.init();
  w.answer.save = fails();
  store.write('rubban.tabs', 1);
  await w.advance(200000);
  const gaps = w.saves.slice(1).map((save, i) => save.at - w.saves[i].at);
  assert.deepEqual(gaps, [2000, 4000, 8000, 16000, 32000, 60000, 60000]);
  const before = w.saves.length;
  store.write('rubban.dock.height', 340); await w.advance(300);
  assert.equal(w.saves.length, before + 1);
  w.answer.save = null; await w.advance(60000);
  assert.deepEqual(w.file.values, { 'rubban.tabs': 1, 'rubban.dock.height': 340 });
  store.write('rubban.tabs', 2); await w.advance(300);
  assert.equal(w.file.values['rubban.tabs'], 2, 'after a success it is 300 ms again');
});

test('a page that is hidden or closed sends at once in a request that outlives it, the small changes first', async () => {
  const w = world(); const store = w.page(); await store.init();
  store.write('rubban.advisor.suppressed', 'x'.repeat(100_000)); store.write('rubban.tabs', 1); store.write('rubban.sidebarCollapsed', true);
  store.flush();
  assert.deepEqual(w.saves.map(save => [Object.keys(save.set), save.keepalive]), [[['rubban.tabs', 'rubban.sidebarCollapsed'], true], [['rubban.advisor.suppressed'], false]]);
  await w.advance(1000);
  assert.equal(Object.keys(w.file.values).length, 3);
  assert.equal(w.copy.has(PENDING), false);
  store.flush();
  assert.equal(w.saves.length, 2, 'nothing left to send');
  // Hidden, then closed: the second event does not send the same again. A save that is on its way in
  // an ordinary request is sent again, as it ends with the page.
  const answer = gate(); w.answer.save = answer.wait;
  store.write('rubban.tabs', 2); await w.advance(300);
  store.flush(); store.flush();
  assert.deepEqual(w.saves.slice(2).map(save => save.keepalive), [false, true]);
  answer.open(); await w.advance(1000);
  assert.equal(w.saves.length, 4);
});

test('a page closed before its last save arrived starts with that change', async () => {
  const w = world({ values: { 'rubban.tabs': 'file' }, savedAt: 5 }); const store = w.page(); await store.init();
  store.write('rubban.tabs', 'mine');
  w.answer.save = () => new Promise(() => {}); // the server stopped with the window
  store.flush();
  w.answer.save = null;
  const next = w.page(); await next.init();
  assert.equal(next.read('rubban.tabs', null), 'mine');
  await w.advance(300);
  assert.equal(w.file.values['rubban.tabs'], 'mine');
});

test('a value the web view has no room for reaches the file and leaves no old copy behind', async () => {
  const w = world({ values: { 'rubban.promql': 'up' }, savedAt: 5, room: 200 });
  const store = w.page(); await store.init();
  store.write('rubban.promql', 'x'.repeat(300));
  assert.equal(w.copy.has('rubban.promql'), false);
  assert.equal(w.copy.has(PENDING), false, 'no mark either: a mark without a value means deleted');
  await w.advance(300);
  assert.equal(w.file.values['rubban.promql'].length, 300);
  const next = w.page(); await next.init(); await w.advance(1000);
  assert.equal(next.read('rubban.promql', '').length, 300);
});

test('another window\'s change is read from memory and is that window\'s to send', async () => {
  const w = world({ values: { 'rubban.sidebarCollapsed': false }, savedAt: 5 });
  const one = w.page(); await one.init(); const two = w.page(); await two.init();
  one.write('rubban.sidebarCollapsed', true); two.changedElsewhere('rubban.sidebarCollapsed', 'true');
  two.write('rubban.dock.height', 340); one.changedElsewhere('rubban.dock.height', '340');
  assert.equal(two.read('rubban.sidebarCollapsed', false), true);
  assert.deepEqual(Object.keys(w.marks()).sort(), ['rubban.dock.height', 'rubban.sidebarCollapsed'], 'one list for both windows');
  await w.advance(300);
  assert.deepEqual(w.saves.map(save => save.set), [{ 'rubban.sidebarCollapsed': true }, { 'rubban.dock.height': 340 }]);
  assert.equal(w.copy.has(PENDING), false);
  // Both change the same key: the later one stays.
  one.write('rubban.tabs', 'one'); two.changedElsewhere('rubban.tabs', '"one"'); two.write('rubban.tabs', 'two'); one.changedElsewhere('rubban.tabs', '"two"');
  await w.advance(300);
  assert.equal(w.file.values['rubban.tabs'], 'two');
  one.changedElsewhere('rubban.tabs', null);
  assert.equal(one.read('rubban.tabs', 'none'), 'none');
  one.changedElsewhere(PENDING, '{"rubban.tabs":1}'); one.changedElsewhere(null, null); one.changedElsewhere('rubban.theme', 'dark');
  await w.advance(1000);
  assert.equal(w.saves.length, 3);
});

test('two browsers on one data folder keep each other\'s keys', async () => {
  const a = world(); const b = world(); b.file = a.file;
  const one = a.page(); await one.init(); const two = b.page(); await two.init();
  one.write('rubban.tabs', ['a']); two.write('rubban.table.resource:pods', { hidden: ['node'] });
  await a.advance(300); await b.advance(300);
  assert.deepEqual(a.file.values, { 'rubban.tabs': ['a'], 'rubban.table.resource:pods': { hidden: ['node'] } });
});

test('the theme and the once-only message stay in the web view', async () => {
  const w = world({ web: { 'rubban.migratedToast': 'old' }, raw: { 'rubban.theme': 'dark' }, values: { 'rubban.theme': 'light', 'rubban.migratedToast': 'x' }, savedAt: 5 });
  const store = w.page(); await store.init();
  assert.equal(store.read('rubban.migratedToast', ''), 'old');
  store.write('rubban.migratedToast', 'new');
  await w.advance(1000);
  assert.equal(w.saves.length, 0);
  assert.equal(w.copy.get('rubban.theme'), 'dark', 'a bare word, as theme.js wrote it');
  assert.equal(w.webValue('rubban.migratedToast'), 'new');
});

test('a large first upload goes in several requests the server accepts', async () => {
  const web = Object.fromEntries(Array.from({ length: 12 }, (_, i) => [`rubban.table.t${i}`, 'é'.repeat(100_000)]));
  const w = world({ web }); const store = w.page(); await store.init(); await w.advance(3000);
  assert.equal(Object.keys(w.file.values).length, 12);
  assert.ok(w.saves.length > 1);
  for (const save of w.saves) assert.ok(new TextEncoder().encode(JSON.stringify({ set: save.set })).length <= 1024 * 1024);
});

test('without storage, or before init, it works from memory', async () => {
  const blocked = { get length() { throw new Error('SecurityError'); }, getItem() { throw new Error('SecurityError'); }, setItem() { throw new Error('SecurityError'); }, removeItem() { throw new Error('SecurityError'); } };
  for (const storage of [null, blocked]) {
    let sent = 0;
    const store = createStore({ storage, load: async () => ({ values: { 'rubban.tabs': 1 }, savedAt: 1 }), save: async () => { sent++; return { savedAt: 2 }; } });
    store.write('rubban.sidebarCollapsed', true);
    assert.equal(store.read('rubban.sidebarCollapsed', false), true);
    store.flush();
    assert.equal(sent, 0, 'nothing is sent before the file was read');
    await store.init();
    assert.equal(store.read('rubban.tabs', null), 1);
    store.flush();
    assert.equal(sent, 1);
  }
});

// Source contracts: one module talks to the web view's storage, and nothing runs before it is loaded.
const source = file => readFileSync(new URL(file, import.meta.url), 'utf8');
test('only store.js and theme.js use the web view\'s storage', () => {
  const vendored = ['vendor.js', 'xterm.js', 'addon-fit.js'];
  const users = readdirSync(new URL('.', import.meta.url)).filter(file => file.endsWith('.js') && !vendored.includes(file) && /\blocalStorage\b/.test(source(file)));
  assert.deepEqual(users, ['store.js', 'theme.js']);
});
test('the page starts with boot.js: the theme, then the store, then the app', () => {
  const html = source('index.html');
  assert.deepEqual([...html.matchAll(/<script\b/g)].length, 2, 'and with the desktop bridge, nothing else');
  // A module runs after the document is parsed, so after the bridge; blocking="render" holds the first
  // paint until it has set the theme.
  assert.match(html.slice(0, html.indexOf('</head>')), /<script type="module" src="\/boot\.js" blocking="render"><\/script>/);
  assert.match(html, /<script src="\/desktop-bridge\.js"><\/script>/);
  const steps = ['applyTheme(storedTheme());', 'await store.init();', 'await import(\'./app.js\');'].map(step => source('boot.js').indexOf(step));
  assert.ok(steps[0] > 0 && steps[0] < steps[1] && steps[1] < steps[2], String(steps));
  assert.deepEqual([...source('boot.js').matchAll(/^import .* from '(.+)';$/gm)].map(match => match[1]), ['./theme.js', './store.js'], 'nothing else is loaded before the store is ready');
  assert.doesNotMatch(source('store.js') + source('theme.js'), /^import /m, 'and they load nothing themselves');
});
