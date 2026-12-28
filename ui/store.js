// What the page remembers between starts: open tabs, open sidebar groups, sorting, hidden columns
// and widths, filters, snoozes. The data folder keeps it for the user (ui-state.json, whatever the
// port or the browser profile). The web view's storage keeps a copy: it holds a change until the
// file has it, and tells the other windows. Reads come from memory, so nothing waits for either.
//
// boot.js runs init() before it loads any other module. createStore takes its storage, transport
// and clock, so Node can test it; the page's own store is at the end of this file.

const PENDING = 'rubban.store.pending'; // the keys the file has not confirmed, each with the time of its change
const THEME = 'rubban.theme'; // theme.js keeps this one: a bare word, the theme of preferences.json for the first paint
const TOAST = 'rubban.migratedToast'; // said once per web view

const SEND_AFTER_MS = 300; // changes made within this time go in one request
const START_LIMIT_MS = 1500; // the page does not wait longer than this for the file
const REQUEST_LIMIT_MS = 10000; // a save that is not answered in this time counts as failed
const RETRY_MAX_MS = 60000;
const REQUEST_BYTES = 1024 * 1024; // the server reads at most 2 MiB
const KEEPALIVE_BYTES = 60 * 1024; // browsers refuse more than 64 KiB in a request that outlives its page

const bytes = text => new TextEncoder().encode(text).length;
const timeOf = mark => Number(mark?.at ?? mark) || 0;
const isJSON = text => { try { JSON.parse(text); return true; } catch { return false; } };

export function createStore({ storage = null, load, save, now = Date.now, setTimer = setTimeout, clearTimer = clearTimeout, warn = () => {} }) {
  const memory = new Map(); // key → its value as JSON text
  // key → { at, refused, kept, leaving }: the changes the file does not have. Another change of the
  // key is another entry, so the answer to a save confirms what it carried and nothing later.
  const pending = new Map();
  const newer = new Set(); // keys changed since the page started, here or in another window: init()'s answer is older
  let fileTime = 0; // when the file was last saved, as far as this page knows
  let ready = false; let busy = false; let failures = 0;
  let timer = null; let due = 0;

  const remembered = key => key.startsWith('rubban.') && key !== THEME && key !== PENDING;
  const shared = key => remembered(key) && key !== TOAST;
  const change = kept => ({ at: Math.max(now(), fileTime + 1), refused: false, kept, leaving: false });

  // ---- The web view's copy ------------------------------------------------------------------------
  // The storage may be blocked or full. A value that does not fit takes its old copy with it, or the
  // next start would take that for the latest choice.
  function keep(key, text) {
    if (!storage) return false;
    try { if (text === null) storage.removeItem(key); else storage.setItem(key, text); return true; } catch { /* Full: the file still gets it. */ }
    try { storage.removeItem(key); } catch { /* Blocked. */ }
    return false;
  }
  function readMarks() {
    try { const marks = JSON.parse(storage.getItem(PENDING)); return marks && typeof marks === 'object' ? marks : {}; } catch { return {}; }
  }
  // The marks are one list for all windows of a browser: a window takes out only what it settled.
  // A change the web view could not keep is not marked, as a mark without a value means deleted.
  function writeMarks(settled = []) {
    const marks = readMarks();
    for (const [key, entry] of settled) if (timeOf(marks[key]) <= entry.at) delete marks[key];
    for (const [key, entry] of pending) if (entry.kept) marks[key] = entry.refused ? { at: entry.at, refused: true } : entry.at;
    keep(PENDING, Object.keys(marks).length ? JSON.stringify(marks) : null);
  }
  function loadCopy() {
    for (let i = 0; i < (storage?.length || 0); i++) {
      const key = storage.key(i); const text = storage.getItem(key);
      if (remembered(key) && text !== 'null' && isJSON(text)) memory.set(key, text);
    }
    for (const [key, mark] of Object.entries(readMarks())) {
      if (!shared(key) || (!memory.has(key) && storage.getItem(key) !== null)) continue; // damaged here: the file decides
      pending.set(key, { at: timeOf(mark), refused: Boolean(mark?.refused), kept: true, leaving: false });
    }
  }
  try { loadCopy(); } catch { /* Blocked: the page starts from the file alone. */ }

  // ---- Reading and writing ------------------------------------------------------------------------
  function read(key, fallback) {
    try { return JSON.parse(memory.get(key)) ?? fallback; } catch { return fallback; }
  }
  // null deletes. Writing what is already there is not a change.
  function write(key, value) {
    let text;
    try { text = JSON.stringify(value ?? null) ?? 'null'; } catch { return; }
    if (text === 'null') text = null;
    if ((memory.get(key) ?? null) === text) return;
    if (text === null) memory.delete(key); else memory.set(key, text);
    const kept = keep(key, text);
    if (!shared(key)) return;
    newer.add(key);
    pending.set(key, change(kept));
    writeMarks();
    schedule(SEND_AFTER_MS);
  }
  // Another window of this browser changed a key; it sends the change itself.
  function changedElsewhere(key, text) {
    if (!key || !remembered(key)) return;
    if (text === null) memory.delete(key); else memory.set(key, text);
    newer.add(key);
    pending.delete(key);
  }

  // ---- Sending ------------------------------------------------------------------------------------
  const unsent = () => [...pending].filter(([, entry]) => !entry.refused && !entry.leaving);
  function schedule(delay) {
    if (!ready || busy || !unsent().length || (timer !== null && due <= now() + delay)) return;
    clearTimer(timer);
    due = now() + delay;
    timer = setTimer(() => { timer = null; sendNext(); }, delay);
  }
  // As many changes as fit in one request; the first goes whatever its size.
  function take(entries, limit) {
    const batch = []; const parts = []; let size = bytes('{"set":{}}');
    for (const [key, entry] of entries) {
      const part = `${JSON.stringify(key)}:${memory.get(key) ?? 'null'}`;
      const next = size + bytes(part) + 1;
      if (batch.length && next > limit) break;
      batch.push([key, entry]); parts.push(part); size = next;
    }
    return { batch, size, body: `{"set":{${parts.join(',')}}}` };
  }
  async function send({ batch, body }, keepalive = false) {
    for (const [, entry] of batch) entry.leaving = keepalive;
    try {
      const answer = await save(body, { keepalive });
      failures = 0;
      settle(batch, answer);
    } catch (error) {
      for (const [, entry] of batch) entry.leaving = false;
      // 413: a value larger than the server reads at all is refused like one larger than it keeps.
      if (error?.status === 413) settle(batch, { refused: Object.fromEntries(batch.map(([key]) => [key, error.message])) });
      else failures++;
    }
  }
  function settle(batch, { savedAt = 0, refused = {} } = {}) {
    const settled = [];
    for (const [key, entry] of batch) {
      if (pending.get(key) !== entry) continue; // changed again meanwhile
      if (refused?.[key]) { entry.refused = true; warn(`${key} is kept in this browser only: ${refused[key]}`); continue; }
      pending.delete(key); settled.push([key, entry]);
    }
    // What is left is not in the file as it was saved just now, so it is newer than that.
    fileTime = Math.max(fileTime, savedAt);
    for (const entry of pending.values()) entry.at = Math.max(entry.at, fileTime + 1);
    writeMarks(settled);
  }
  // One request at a time, so an older value never arrives after a newer one.
  async function sendNext() {
    if (busy || !unsent().length) return;
    busy = true;
    await send(take(unsent(), REQUEST_BYTES));
    busy = false;
    schedule(failures ? Math.min(RETRY_MAX_MS, 1000 * 2 ** failures) : SEND_AFTER_MS);
  }
  // The page is hidden or going away: send now, in a request that outlives it. The smallest changes
  // go first, so one large value does not keep the tabs from being saved. What does not fit goes the
  // ordinary way, and again at the next start if the page was gone before it arrived.
  function flush() {
    if (!ready || !unsent().length) return;
    const entries = unsent().sort(([a], [b]) => (memory.get(a)?.length || 0) - (memory.get(b)?.length || 0));
    const first = take(entries, KEEPALIVE_BYTES);
    const rest = entries.slice(first.batch.length);
    send(first, first.size <= KEEPALIVE_BYTES).then(() => schedule(SEND_AFTER_MS));
    if (rest.length) send(take(rest, REQUEST_BYTES)).then(() => schedule(SEND_AFTER_MS));
  }

  // ---- Start --------------------------------------------------------------------------------------
  // The file wins, except over a change it does not have yet. What only the web view has is sent: it
  // is from before there was a file, or the file was lost.
  function merge({ values, savedAt = 0 }) {
    const file = values || {};
    const settled = [];
    fileTime = Math.max(fileTime, savedAt);
    for (const key of new Set([...Object.keys(file), ...memory.keys(), ...pending.keys()])) {
      const entry = pending.get(key);
      if (!shared(key) || newer.has(key) || entry?.at >= savedAt) continue;
      if ((file[key] ?? null) !== null) {
        const text = JSON.stringify(file[key]);
        if (memory.get(key) !== text) { memory.set(key, text); keep(key, text); }
      } else if (memory.has(key)) {
        if (!entry?.refused) pending.set(key, change(true));
        continue;
      }
      if (entry) { pending.delete(key); settled.push([key, entry]); }
    }
    writeMarks(settled);
  }
  // Resolves when memory holds what the page remembers: from the file, or from the web view's copy
  // when the file cannot be read or takes longer than 1.5 s. An answer that comes later still counts
  // for what nobody changed meanwhile.
  async function init() {
    let limit = null;
    const answer = load().then(state => { merge(state); schedule(SEND_AFTER_MS); }).catch(() => { /* The copy is used, and only changes are sent. */ });
    await Promise.race([answer, new Promise(resolve => { limit = setTimer(resolve, START_LIMIT_MS); })]);
    clearTimer(limit);
    ready = true;
    schedule(SEND_AFTER_MS);
  }

  return { init, read, write, flush, changedElsewhere };
}

// ---- The page's store -----------------------------------------------------------------------------
// Without init(), as in the unit tests, it works from memory and sends nothing.
const page = typeof document === 'undefined' ? null : document;
const token = page?.querySelector('meta[name="rubban-token"]')?.content || '';
async function request(options = {}) {
  const response = await fetch('/api/ui-state', { signal: AbortSignal.timeout(REQUEST_LIMIT_MS), ...options, headers: { 'X-Rubban-Token': token, ...(options.body ? { 'Content-Type': 'application/json' } : {}) } });
  const answer = await response.json().catch(() => ({}));
  if (!response.ok) throw Object.assign(new Error(answer.error || `HTTP ${response.status}`), { status: response.status });
  return answer;
}
function webViewStorage() { try { return page ? localStorage : null; } catch { return null; } }

export const store = createStore({
  storage: webViewStorage(),
  load: () => request(),
  save: (body, { keepalive }) => request({ method: 'PUT', body, keepalive }),
  warn: message => console.warn(message),
});
export const readStore = store.read;
export const writeStore = store.write;

if (page) {
  window.addEventListener('storage', event => store.changedElsewhere(event.key, event.newValue));
  page.addEventListener('visibilitychange', () => { if (page.visibilityState === 'hidden') store.flush(); });
  window.addEventListener('pagehide', () => store.flush());
}
