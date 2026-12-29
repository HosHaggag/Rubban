// Embedded web consoles (RabbitMQ's, and those of the add-ons) that stay as they are left. Each runs
// in an iframe in #console-host, beside the page area that render() draws again: another view, tab
// or namespace only takes it off the screen, and its document, what was typed in it and its scroll
// position stay. An iframe is never moved in the page, which would load it again. The page of a
// console is a bar in #main, drawn by consolePage(def). A console is another origin (a proxy with a
// port of its own, internal/features/forwards), and the two talk by messages checked by origin and
// source; the login never passes through here to get into the console.
import { $, state, hooks, el, button, info, loading, empty, displayError, toast, task, api, readStore, writeStore } from './kit.js';
import { consoleKey, inNamespace, chooseInstance, sameInstances, toClose, rememberPlace, originFor, frameAddress, tunnelOf, sourceOf, statusLine, PHASES } from './consoles-core.js';

const PLACES = 'rubban.consoles.places'; // console → where it was
const CHOSEN = 'rubban.consoles.chosen'; // [context, console id] → the instance shown last
const DETAILS = 'rubban.consoles.details'; // whether the bar's Details are open

// Open consoles by their key: { key, context, id, def, instance, box, frame, opened, origin, place,
// phase, tunnel, user, login, shownAt, … }.
const entries = new Map();
let front = null; // the console on screen
let paint = null; // draws the bar on screen again
const pages = new Map(); // [context, console id] → { items, read, shown }: what its page drew last
const closing = new Map(); // key → the request that closes it, which opening it again waits for
const closedByHand = new Set(); // keys: opened again, these sign in anew
const host = () => $('#console-host');

// ---- The host -----------------------------------------------------------------------------------
function tellShown(entry, shown) {
  if (entry.told === shown || !entry.frame?.contentWindow) return;
  entry.told = shown;
  entry.frame.contentWindow.postMessage({ type: 'rubban:shown', shown }, entry.origin);
}

// The keyboard is Rubban's while a console is off the screen. `inert` and `visibility` do not reach the
// scripts of a page from another origin: for five seconds after the last click or key in it the page can
// still focus itself, and every key it gets that way gives it five more. All Rubban hears of it is that
// its window lost the focus to that frame. It takes the keyboard back; a page that tries again before it
// is looked at is closed, or it would get a key now and then.
let hadKeyboard = null; // what of Rubban had it last
const noteKeyboard = () => { const at = document.activeElement; if (at && at.tagName !== 'IFRAME') hadKeyboard = at; };
for (const type of ['focusin', 'mouseup', 'keydown']) document.addEventListener(type, noteKeyboard, true);
function guardKeyboard() {
  const taker = [...entries.values()].find(entry => entry !== front && entry.frame && entry.frame === document.activeElement);
  if (!taker) return;
  taker.frame.blur();
  if (hadKeyboard?.isConnected) hadKeyboard.focus({ preventScroll: true });
  if (!taker.tookKeyboard) { taker.tookKeyboard = true; return; }
  taker.turn = {}; taker.frame = null; taker.unloaded = true;
  taker.box.replaceChildren();
  toast(`${taker.def.title} took the keyboard twice while it was not on screen, so Rubban closed its page. It is loaded again when you go back to it.`, true);
}
window.addEventListener('blur', () => setTimeout(guardKeyboard, 0));

// Takes the console on screen off it. render() calls this before it draws a page; a console's page
// puts its console back in the same moment, and the console notices nothing.
export function leaveConsoles() {
  paint = null;
  if (!front) return;
  const left = front; front = null;
  const node = host();
  // Out of sight it keeps its size: a console laid out anew loses its scroll position.
  const { width, height } = node.getBoundingClientRect();
  node.style.width = `${width}px`; node.style.height = `${height}px`;
  node.inert = true;
  $('.workspace').classList.remove('console-view');
  queueMicrotask(() => tellShown(left, front === left));
}

// Puts an open console on screen.
export function showConsole(key) {
  const entry = entries.get(key);
  if (!entry) return;
  const node = host();
  node.style.width = ''; node.style.height = '';
  node.inert = false;
  $('.workspace').classList.add('console-view');
  for (const other of entries.values()) { other.box.classList.toggle('front', other === entry); other.box.inert = other !== entry; }
  if (front && front !== entry) tellShown(front, false);
  front = entry;
  entry.shownAt = Date.now();
  tellShown(entry, true);
  entry.tookKeyboard = false;
  if (entry.unloaded) load(entry);
}

export const consoleOnScreen = () => Boolean(front);
// For the pages of the add-ons: which consoles are open, and whether one is on screen now.
export const openConsoles = () => [...entries.values()].map(({ key, context, id, instance }) => ({ key, context, id, instance, shown: front?.key === key }));

// ---- Opening, loading again, closing --------------------------------------------------------------
function entryFor(def, context, instance) {
  const key = consoleKey(context, def.id, instance);
  let entry = entries.get(key);
  if (entry) { entry.def = def; entry.instance = instance; return entry; }
  for (const { entry: old } of toClose([...entries.values()].map(item => ({ entry: item, front: item === front, shownAt: item.shownAt })))) closeConsole(old);
  entry = { key, context, id: def.id, def, instance, box: el('div', { class: 'console-box' }), place: readStore(PLACES, {})[key] || def.place || '', phase: 'opening', shownAt: Date.now() };
  entries.set(key, entry);
  host().append(entry.box);
  load(entry, { fresh: closedByHand.delete(key) });
  return entry;
}

// Opens the console on the server and loads it into a new frame, at the place it was. fresh: the user
// asked for it, so a login that was refused before is tried again.
async function load(entry, { fresh = false } = {}) {
  const turn = entry.turn = {}; // a later load takes over
  Object.assign(entry, { phase: 'opening', tunnel: undefined, reason: '', login: null, loginError: '', frame: null, unloaded: false });
  entry.box.replaceChildren(loading(`Starting a port forward to ${entry.instance.namespace}/${entry.instance.service}…`));
  // Details, drawn meanwhile, wait for it.
  entry.opening = (async () => { await closing.get(entry.key); return entry.def.open(entry.instance, AbortSignal.timeout(60000)); })();
  changed(entry);
  try {
    const opened = await entry.opening;
    if (entry.closed) { release(opened.embedPort); return; }
    if (entry.turn !== turn) return;
    entry.opened = opened; entry.openedAt = Date.now();
    entry.origin = originFor(opened, location.hostname);
    entry.port = Number(new URL(entry.origin).port);
    hold(entry);
    Object.assign(entry, { phase: '', fresh, told: undefined });
    // A console whose page starts elsewhere than at "/" says so when it is opened.
    entry.place ||= opened.path || entry.instance.path || '';
    entry.frame = el('iframe', { class: 'console-frame', title: `${entry.def.title} · ${entry.instance.namespace}/${entry.instance.service}`, src: frameAddress(entry.origin, entry.place), sandbox: 'allow-scripts allow-same-origin allow-forms allow-popups allow-downloads allow-modals', referrerpolicy: 'no-referrer' });
    // A page without the bridge in it (a text, a file) says nothing, and needs no sign-in to be open.
    entry.frame.addEventListener('load', () => { if (!entry.phase && !entry.def.credentials) { entry.phase = 'open'; changed(entry); } });
    entry.box.replaceChildren(entry.frame);
    hooks.forwardsChanged?.();
  } catch (error) {
    if (entry.closed || entry.turn !== turn) return;
    entry.phase = 'failed';
    entry.box.replaceChildren(el('div', { class: 'console-note' }, info(`Could not open the ${entry.def.title} console: ${error.message}`, 'error'), button('Try again', () => load(entry, { fresh: true }), 'primary compact')));
  }
  changed(entry);
}

// The server has one console for all windows on it. Each window that shows it holds a lock the others
// can see, which the browser lets go of when the window ends; the last one to let go closes the console.
const lockOf = port => `rubban.console.${port}`;
function hold(entry) {
  if (entry.held?.port === entry.port || !navigator.locks) return;
  entry.held?.letGo();
  let end; const until = new Promise(resolve => { end = resolve; });
  const over = navigator.locks.request(lockOf(entry.port), { mode: 'shared' }, () => until).catch(() => {});
  entry.held = { port: entry.port, letGo() { end(); return over; } };
}
async function release(port, held) {
  const close = () => api(`/api/consoles/${port}`, { method: 'DELETE' }).catch(() => { /* It is closed already, or Rubban is. */ });
  await held?.letGo();
  await (navigator.locks ? navigator.locks.request(lockOf(port), { ifAvailable: true }, lock => (lock ? close() : null)) : close());
  hooks.forwardsChanged?.();
}

function closeConsole(entry) {
  entry.closed = true;
  entries.delete(entry.key);
  if (front === entry) leaveConsoles();
  entry.box.remove();
  if (!entry.opened) return; // still opening: closed when it is open
  const request = release(entry.port, entry.held).finally(() => { if (closing.get(entry.key) === request) closing.delete(entry.key); });
  closing.set(entry.key, request);
}
// Closes every console of a cluster, or of one kind in it, except the one on screen. Their tunnels go
// with them.
export function closeConsolesOf({ context, id }) {
  for (const entry of [...entries.values()]) if (entry !== front && (context === undefined || entry.context === context) && (id === undefined || entry.id === id)) closeConsole(entry);
}
// Consoles go with the last tab of their cluster.
export function keepConsolesOf(contexts) {
  for (const entry of [...entries.values()]) if (!contexts.includes(entry.context)) closeConsole(entry);
}

// ---- What a console says --------------------------------------------------------------------------
const changed = entry => { if (entry === front) paint?.(); };

window.addEventListener('message', event => {
  const entry = [...entries.values()].find(item => item.frame && event.source === item.frame.contentWindow && event.origin === item.origin);
  const { type, place, user } = event.data || {};
  if (!entry || typeof type !== 'string') return;
  if (type === 'rubban:ready') {
    entry.frame.contentWindow.postMessage({ type: 'rubban:connect', place: entry.place, fresh: Boolean(entry.fresh) }, entry.origin);
    entry.fresh = false;
    entry.told = undefined; tellShown(entry, entry === front); // another document, which knows nothing yet
    if (!entry.phase || entry.phase === 'waiting') entry.phase = entry.def.credentials ? '' : 'open';
  } else if (type === 'rubban:place') {
    entry.place = place;
    const places = readStore(PLACES, {}); const next = rememberPlace(places, entry.key, place);
    if (next !== places) writeStore(PLACES, next);
    return;
  } else if (PHASES[type]) {
    entry.phase = PHASES[type];
    if (user) entry.user = user;
    if (entry.phase === 'unreadable') readLogin(entry).then(() => { entry.reason = entry.loginError; changed(entry); });
  }
  changed(entry);
});

// Every list of port forwards goes through here: the tunnel of a console is one of them. A list that
// was asked for before the console was open says nothing about it.
export function noteTunnels(forwards, askedAt) {
  for (const entry of entries.values()) {
    if (!entry.opened || askedAt < entry.openedAt || entry.phase === 'opening') continue;
    const tunnel = tunnelOf(forwards, entry.port);
    if (JSON.stringify(tunnel) === JSON.stringify(entry.tunnel)) continue;
    entry.tunnel = tunnel;
    changed(entry);
  }
}

// The user name and password, for Details only, read when they are asked for. The server reads them for
// the console that is open: by the name of its context they would be another cluster's once the name
// points there. A console that could not be opened has only that name.
async function readLogin(entry) {
  if (entry.login) return;
  const { turn } = entry; entry.loginError = '';
  await entry.opening.catch(() => {});
  const signal = AbortSignal.timeout(30000);
  try { const login = await (entry.phase === 'failed' ? entry.def.credentials(entry.instance, signal) : api(`/api/consoles/${entry.port}/credentials`, { method: 'POST', body: {}, signal })); if (entry.turn === turn) entry.login = login; } catch (error) { entry.loginError = error.message; }
}

// ---- The page of a console --------------------------------------------------------------------------
// def describes one kind of console in the cluster in front:
//   id, title, description, emptyTitle, emptyText
//   list(signal)          the instances in the namespace shown, as GET /api/addons/consoles lists them
//   open(instance, signal)         what the server's open route answers ({ origin, localPort, … })
//   credentials(instance, signal)  { username, password } for Details; null: no sign-in
//   facts(instance)       texts or nodes for Details
//   note                  one plain sentence for the bar
//   place                 where the console starts the first time ("/"); after that, where it was
//   chosen                the instance to show first, when none was shown yet
//   away()                where Close leads; the cluster's Overview without it
export function consolePage(def) {
  const signal = state.pageAbort.signal;
  const { context, namespace } = state;
  const root = el('div', { class: 'console-page' });
  const heading = el('h1', { text: def.title, title: def.description || '' });
  if (!context) { root.append(heading, empty('Choose a cluster', `Select a kubeconfig context to find ${def.title} in it.`)); return root; }

  const scope = JSON.stringify([context, def.id]);
  if (!pages.has(scope)) pages.set(scope, { items: [], read: new Set(), shown: undefined });
  const memory = pages.get(scope);
  let failure = null;

  function draw() {
    const items = inNamespace(memory.items, namespace);
    // The console on screen stays there while its Service is missing from the list.
    const shown = [...entries.values()].find(entry => entry.context === context && entry.id === def.id && entry.instance.id === memory.shown);
    if (shown && inNamespace([shown.instance], namespace).length && !items.some(item => item.id === memory.shown)) items.unshift(shown.instance);
    const instance = chooseInstance(items, memory.shown, readStore(CHOSEN, {})[scope] ?? def.chosen);
    if (!instance) {
      leaveConsoles();
      const read = memory.read.has(namespace) || memory.read.has('*');
      root.replaceChildren(el('div', { class: 'console-bar' }, heading, el('span', { class: 'spacer' }), button('↻ Refresh', read ? readList : null, 'compact')),
        failure ? displayError(failure) : read ? empty(def.emptyTitle, def.emptyText) : loading(`Looking for ${def.title}…`));
      return;
    }
    show(items, instance);
  }

  function show(items, instance) {
    const entry = entryFor(def, context, instance);
    memory.shown = instance.id;
    const chosen = readStore(CHOSEN, {});
    if (chosen[scope] !== instance.id) writeStore(CHOSEN, { ...chosen, [scope]: instance.id });
    const bar = consoleBar(entry, items, { heading, pick: id => { memory.shown = id; draw(); }, refresh: readList });
    root.replaceChildren(bar.node);
    showConsole(entry.key);
    paint = bar.paint;
    paint();
    hooks.forwardsChanged?.();
  }

  async function readList() {
    try {
      const answer = await def.list(signal);
      if (signal.aborted) return;
      failure = null;
      const items = Array.isArray(answer) ? answer : answer.items;
      const next = namespace === '*' ? items : [...memory.items.filter(item => item.namespace !== namespace), ...items].sort((a, b) => a.id.localeCompare(b.id));
      const known = memory.read.has(namespace) && sameInstances(next, memory.items);
      memory.read.add(namespace); memory.items = next;
      if (!known) draw();
    } catch (error) {
      if (signal.aborted) return;
      failure = error;
      if (front) toast(`The list of ${def.title} consoles could not be read again: ${error.message}`, true); else draw();
    }
  }

  draw();
  readList();
  return root;
}

// The bar above a console: one row, and its Details when they are unfolded.
function consoleBar(entry, items, { heading, pick, refresh }) {
  const { def, instance } = entry;
  const nameOf = item => `${item.namespace} / ${item.service}`;
  const picker = items.length > 1
    ? el('select', { class: 'compact-select', 'aria-label': `${def.title} instance`, onchange: event => pick(event.target.value) }, items.map(item => el('option', { value: item.id, text: nameOf(item) })))
    : el('strong', { class: 'mono', text: nameOf(instance) });
  if (items.length > 1) picker.value = instance.id;
  const status = el('span', { role: 'status' });
  const details = el('div', { class: 'console-details', id: 'console-details' });
  const detailsButton = button('Details', () => { writeStore(DETAILS, !readStore(DETAILS, false)); drawDetails(); }, 'compact');
  detailsButton.setAttribute('aria-controls', 'console-details');
  const openButton = button('↗ Open in browser', () => hooks.openExternal?.(`${instance.scheme === 'https' ? 'https' : 'http'}://localhost:${entry.tunnel?.localPort || entry.opened.localPort}${frameAddress(entry.origin, entry.place).slice(entry.origin.length)}`), 'compact');
  const again = button('↻', refresh, 'icon-button');
  again.title = `Look for ${def.title} again. The console stays as it is.`; again.setAttribute('aria-label', `Refresh the list of ${def.title} instances`);
  const reload = button('↻ Reload console', () => load(entry, { fresh: true }), 'compact');
  reload.title = 'Load the console again, at the same place';
  const close = button('✕ Close', () => { closedByHand.add(entry.key); closeConsole(entry); if (def.away) def.away(); else hooks.openView('overview'); }, 'compact');
  close.title = 'Close the console and its port forward';
  const note = def.note || instance.note;
  const node = el('div', {},
    el('div', { class: 'console-bar' }, heading, picker, again, status, el('div', { class: 'console-actions' }, detailsButton, reload, openButton, close)),
    note ? el('p', { class: 'console-remark', text: note }) : null, details);

  let revealed = false; let drawnFor = null; // the load the login in Details is of
  function drawDetails() {
    const open = Boolean(readStore(DETAILS, false));
    detailsButton.setAttribute('aria-expanded', String(open)); detailsButton.classList.toggle('active', open);
    details.classList.toggle('hidden', !open);
    drawnFor = entry.turn;
    if (!open) return;
    details.replaceChildren(...[
      def.description ? el('p', { text: def.description }) : null,
      el('div', { class: 'console-facts' }, [def.facts?.(instance) || []].flat().filter(Boolean).map(fact => (fact instanceof Node ? fact : el('span', { text: fact })))),
      def.credentials ? loginRow() : null,
    ].filter(Boolean));
  }
  function loginRow() {
    const user = el('span', { class: 'mono' }); const password = el('span', { class: 'mono' });
    const source = el('span', {});
    const fill = () => {
      const { login, loginError } = entry; const blank = loginError ? '—' : '…';
      user.textContent = login ? login.username : blank;
      password.textContent = login ? (revealed ? login.password : '•'.repeat(Math.min(16, Math.max(8, login.password.length)))) : blank;
      source.textContent = loginError ? `The login could not be read: ${loginError}` : instance.login ? `From ${sourceOf(instance.login)}` : '';
      source.classList.toggle('warn-text', Boolean(loginError));
    };
    const reveal = button('Reveal', () => { revealed = !revealed; reveal.textContent = revealed ? 'Hide' : 'Reveal'; fill(); }, 'quiet compact');
    reveal.textContent = revealed ? 'Hide' : 'Reveal';
    const copy = (what, pickValue) => { const node = button('Copy', task(async () => { await readLogin(entry); fill(); if (!entry.login) throw new Error(entry.loginError); await navigator.clipboard.writeText(pickValue(entry.login)); toast(`${what} copied.`); }), 'quiet compact'); node.setAttribute('aria-label', `Copy ${what.toLowerCase()}`); return node; };
    fill();
    if (!entry.login) readLogin(entry).then(fill);
    return el('div', { class: 'console-login' }, el('span', { text: 'Username' }), user, copy('Username', login => login.username), el('span', { text: 'Password' }), password, reveal, copy('Password', login => login.password), source);
  }
  drawDetails();
  return {
    node,
    paint() {
      if (drawnFor !== entry.turn) drawDetails();
      const line = statusLine({ phase: entry.phase, tunnel: entry.tunnel, product: def.title, service: instance.service, context: entry.context, user: entry.user, login: instance.login, reason: entry.reason });
      if (status.textContent !== line.text) status.textContent = line.text;
      status.className = `console-status ${line.level}`;
      openButton.disabled = !entry.opened || ['stopped', 'lost'].includes(entry.tunnel?.state);
    },
  };
}
