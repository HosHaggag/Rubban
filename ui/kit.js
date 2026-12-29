// Shared UI kit: application state, DOM helpers, the local API client, tables, menus and
// small layout primitives. Feature modules import from here; app.js wires the hooks.
import { windowRange, covers, planColumns, rowTarget } from './virtual.js';
import { explainError } from './errors.js';
import { loadingText } from './feed-staging.js';
import { readStore, writeStore } from './store.js';
import { placeMenu, placeAt, columnMenu, listMenu } from './menus-core.js';
import { returnTo, keepFocus } from './focus.js';
export const $ = (selector, root = document) => root.querySelector(selector);
const TOKEN = document.querySelector('meta[name="rubban-token"]')?.content || '';

export const state = { context: '', namespace: '*', contexts: [], contextsError: '', health: null, preferences: {}, addonCatalog: [], discovery: [], tabs: [{ id: 'overview', context: '', namespace: '*', section: 'overview', title: 'Overview', trail: [] }], active: 'overview', renderId: 0, selected: null, sessionGeneration: 0, pageAbort: null, contextAbort: null, extensions: [], pageLive: false, resync: false };
// Late-bound app functions (showResource, openView, render, startLogs, …) assigned by app.js.
export const hooks = {};

export function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined || value === null || value === false) continue;
    if (key.startsWith('on') && typeof value === 'function') node.addEventListener(key.slice(2).toLowerCase(), value);
    else if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = String(value);
    else if (key === 'value') node.value = value;
    else if (key === 'checked' || key === 'disabled') node[key] = Boolean(value);
    else node.setAttribute(key, String(value));
  }
  for (const child of children.flat(Infinity)) if (child !== undefined && child !== null && child !== false) node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  return node;
}
// Modifier key name for shortcut labels: ⌘ on macOS, Ctrl elsewhere (both keys work everywhere).
export const MOD = (globalThis.rubbanDesktop?.platform === 'darwin' || /Mac/i.test(globalThis.navigator?.platform || '')) ? '⌘' : 'Ctrl';
export const button = (label, action, className = '') => el('button', { type: 'button', class: className, onclick: action }, label);
export const badge = (text, type = '') => el('span', { class: `badge ${type}` }, text);
export const actions = (...children) => el('div', { class: 'actions' }, children);
export const output = value => el('pre', { class: 'output', text: typeof value === 'string' ? value : JSON.stringify(value, null, 2) });
export const info = (message, type = 'info') => el('div', { class: `callout ${type}`, text: message });
export const loading = (text = 'Loading from your cluster…') => el('div', { class: 'loading' }, text);
export const mini = (text, trailing) => el('h3', { class: 'mini-title' }, el('span', { text }), trailing);
// The same message twice in a row bumps a counter on the toast already shown instead of stacking up.
export function toast(message, error = false) {
  const region = $('#toast-region');
  const same = [...region.children].find(node => node.dataset.message === String(message));
  if (same) { const count = Number(same.dataset.count || 1) + 1; same.dataset.count = String(count); same.querySelector('.toast-count')?.remove(); same.append(el('b', { class: 'toast-count', text: ` ×${count}` })); clearTimeout(same._timer); same._timer = setTimeout(() => same.remove(), error ? 10000 : 5500); return; }
  const node = el('div', { class: `toast${error ? ' error' : ''}`, role: error ? 'alert' : 'status', text: message });
  node.dataset.message = String(message);
  const close = el('button', { type: 'button', class: 'toast-close', 'aria-label': 'Dismiss', text: '×', onclick: () => node.remove() });
  node.append(close);
  while (region.children.length >= 4) region.firstElementChild.remove();
  region.append(node); node._timer = setTimeout(() => node.remove(), error ? 10000 : 5500);
}
export function task(fn) { return async (...args) => { try { await fn(...args); } catch (error) { if (error?.name !== 'AbortError') toast(error.message, true); } }; }

export async function api(path, options = {}) {
  const url = new URL(path, location.origin);
  for (const [key, value] of Object.entries(options.query || {})) if (value !== undefined && value !== null) url.searchParams.set(key, String(value));
  const pageRead = (!options.method || options.method === 'GET') && !['/api/health', '/api/contexts', '/api/preferences', '/api/namespaces', '/api/discovery'].includes(path);
  const response = await fetch(url, { method: options.method || 'GET', headers: { 'X-Rubban-Token': TOKEN, ...(options.body !== undefined ? { 'Content-Type': 'application/json' } : {}) }, ...(options.body !== undefined ? { body: JSON.stringify(options.body) } : {}), signal: options.signal || (pageRead ? state.pageAbort?.signal : undefined) });
  const result = await response.json().catch(() => ({ error: `HTTP ${response.status}` }));
  if (!response.ok) {
    const error = Object.assign(new Error(result.error || `Request failed (${response.status})`), { status: response.status, code: result.code, plugin: result.plugin, context: result.context });
    if (result.code === 'credentials') hooks.authProblem?.(result.context || options.context || options.query?.context || options.body?.context || state.context, error);
    throw error;
  }
  return result;
}
export const get = (path, query = {}, options = {}) => api(path, { query, ...options });
export const post = (path, body, options = {}) => api(path, { method: 'POST', body, ...options });
export const clusterQuery = (extra = {}) => ({ context: state.context, namespace: state.namespace, ...extra });
export const targetOf = selected => ({ context: selected.context, namespace: selected.namespace, resource: selected.resource, name: selected.name });
export function socketURL(path, query) {
  const url = new URL(path, location.origin);
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  for (const [key, value] of Object.entries({ ...query, token: TOKEN })) if (value !== undefined && value !== null) url.searchParams.set(key, String(value));
  return url;
}

// What the page remembers (tabs, sorting, hidden columns, dock height …) lives in store.js; re-exported
// here because every feature module reads it from the kit.
export { readStore, writeStore, keepFocus };

export function age(timestamp) {
  if (!timestamp) return '—';
  const secs = Math.max(0, (Date.now() - new Date(timestamp).getTime()) / 1000);
  if (!Number.isFinite(secs)) return '—';
  if (secs < 60) return `${Math.floor(secs)}s`;
  if (secs < 3600) return `${Math.floor(secs / 60)}m`;
  if (secs < 86400) { const h = Math.floor(secs / 3600); const m = Math.floor((secs % 3600) / 60); return h < 10 && m ? `${h}h${m}m` : `${h}h`; }
  const d = Math.floor(secs / 86400); const h = Math.floor((secs % 86400) / 3600);
  return d < 10 && h ? `${d}d${h}h` : `${d}d`;
}
export const timeSeconds = timestamp => { const t = new Date(timestamp).getTime(); return Number.isFinite(t) ? t / 1000 : NaN; };
export const dateText = timestamp => { if (!timestamp) return ''; const date = new Date(timestamp); return Number.isFinite(date.getTime()) ? `${age(timestamp)} ago · ${date.toLocaleString()}` : String(timestamp); };

// The status word and tone of a row lives in status.js (pure, so Node can test and benchmark it);
// re-exported here because every feature module imports it from the kit.
export { statusOf } from './status.js';

export const liveKey = item => item.metadata?.uid || `${item.metadata?.namespace || ''}/${item.metadata?.name || ''}`;
export const liveStamp = item => item.metadata?.resourceVersion || '';

// ---- Popup menus (row actions, right-click menus, column chooser) -----------------------------
// The open menu: its node, the boxes its object lies in (scrolling one of them takes the object away from
// the menu) and the way back for the keyboard.
let openMenu = null;
export function closeMenus() { openMenu?.node.remove(); openMenu = null; }
// at = { x, y } opens the menu at the pointer instead of beside the anchor, null for the keyboard's own
// (see placeAt). A menu with nothing to choose is not shown.
export function popupMenu(anchor, items, at) {
  closeMenus();
  const list = tidy(items);
  if (!list.length) return null;
  const menu = el('div', { class: 'popup-menu', role: 'menu' });
  for (const item of list) {
    if (item === '-') { menu.append(el('div', { class: 'menu-sep' })); continue; }
    if (item.heading) { menu.append(el('div', { class: `menu-heading${item.name ? ' of-object' : ''}`, title: item.name }, item.name ? [el('span', { class: 'kind-tag', text: item.heading }), ' ', el('strong', { text: item.name }), item.cluster ? el('span', { class: 'menu-cluster', text: ` in ${item.cluster}` }) : null] : item.heading)); continue; }
    if (item.checkbox) { menu.append(el('label', { class: 'menu-item check' }, el('input', { type: 'checkbox', checked: item.checked, onchange: event => item.onChange(event.target.checked) }), item.label)); continue; }
    // The keyboard goes back to the object first: a dialog or details the item opens return there too.
    menu.append(el('button', { type: 'button', class: `menu-item${item.danger ? ' danger' : ''}`, role: 'menuitem', disabled: item.disabled, title: item.title || '', onclick: event => { event.stopPropagation(); const back = openMenu?.back; closeMenus(); back?.(); item.action(); } }, el('span', { class: 'menu-icon', text: item.icon || '' }), item.label));
  }
  return popup(anchor, menu, at);
}
// No separator at the ends, none twice, and nothing at all when only headings are left.
function tidy(items) {
  const list = (items || []).filter(Boolean).filter((item, index, all) => item !== '-' || (index > 0 && all[index - 1] !== '-'));
  while (list.at(-1) === '-') list.pop();
  return list.some(item => item !== '-' && !item.heading) ? list : [];
}
// Shows any node as a fixed popup next to an anchor (on the body, so panel overflow never clips it, or on
// the open dialog the anchor is in, behind which the body cannot be clicked). Closes on a click elsewhere,
// Escape, window blur, and when a box around the anchor scrolls. Where it goes: placeMenu and placeAt.
export function popup(anchor, menu, at) {
  closeMenus();
  menu.classList.add('popup-menu');
  menu.addEventListener('mousedown', event => event.stopPropagation());
  menu.addEventListener('contextmenu', event => { if (keepsNative(event)) return; event.preventDefault(); event.stopPropagation(); });
  const boxes = new Map(); for (let box = anchor.parentElement; box; box = box.parentElement) boxes.set(box, placeOf(box));
  const back = returnTo(anchor);
  (anchor.closest('dialog[open]') || document.body).append(menu); openMenu = { node: menu, boxes, back };
  const { width, height, top } = menu.getBoundingClientRect(); const viewport = { width: window.innerWidth, height: window.innerHeight };
  const danger = [...menu.querySelectorAll('.menu-item.danger')].map(item => item.getBoundingClientRect());
  const size = { width, height, danger: danger.length ? [danger[0].top - top, danger.at(-1).bottom - top] : null };
  const place = at ? placeMenu(at, size, viewport) : placeAt(anchor.getBoundingClientRect(), size, viewport, at === null);
  menu.style.left = `${place.left}px`; menu.style.top = `${place.top}px`;
  if (place.height) menu.style.maxHeight = `${place.height}px`;
  menu.querySelector('button:not([disabled]), input')?.focus({ preventScroll: true });
  return menu;
}
document.addEventListener('mousedown', closeMenus);
// Only a box that really moved since: the event of a scroll that ended before the menu opened comes later.
const placeOf = box => `${box.scrollTop},${box.scrollLeft}`;
document.addEventListener('scroll', event => {
  const box = event.target === document ? document.documentElement : event.target;
  if (openMenu?.boxes.has(box) && openMenu.boxes.get(box) !== placeOf(box)) closeMenus();
}, { capture: true, passive: true });
// Escape closes only the menu (not the drawer or the dialog behind it) and puts focus back on what
// opened it.
document.addEventListener('keydown', event => {
  if (event.key !== 'Escape' || !openMenu) return;
  const { back, node } = openMenu; const inside = node.contains(document.activeElement) || document.activeElement === document.body;
  closeMenus(); event.preventDefault();
  if (inside) back();
});
// ---- Right-click -------------------------------------------------------------------------------
// Where the web view's own menu stays: with Shift held, in text fields and terminals, and on selected
// text. On a Mac a right press selects the word under it, so what counts is the selection before it.
const TEXT_FIELD = 'input:not([type="checkbox"]):not([type="radio"]):not([type="range"]), textarea, select, [contenteditable], .xterm';
const byPointer = event => event.button === 2 || (event.button === 0 && event.ctrlKey);
let pressedSelection = false;
function onSelection(event) {
  const selection = document.getSelection?.();
  if (!selection || selection.isCollapsed || !selection.rangeCount) return false;
  const range = selection.getRangeAt(0);
  if (event.target.closest?.('pre') && range.intersectsNode(event.target)) return true;
  return [...range.getClientRects()].some(rect => event.clientX >= rect.left && event.clientX <= rect.right && event.clientY >= rect.top && event.clientY <= rect.bottom);
}
document.addEventListener('mousedown', event => { if (byPointer(event)) pressedSelection = onSelection(event); }, { capture: true });
function keepsNative(event) {
  if (event.target.closest?.(TEXT_FIELD)) return true;
  return byPointer(event) && (event.shiftKey || pressedSelection);
}
// Gives what matches `selector` under `root` (or `root` itself, without one) a menu: items(node, event)
// answers its list, or nothing when it has none there. `root` lives as long as the view, its children come
// and go. The innermost match wins, also between several calls on one root and between nested roots.
// Shift+F10 and the Menu key come without a pointer and open the menu beside the element.
const menuRoots = new WeakMap();
export function contextMenu(root, selector, items) {
  const known = menuRoots.get(root);
  if (known) { known.push({ selector, items }); return; }
  const entries = [{ selector, items }]; menuRoots.set(root, entries);
  root.addEventListener('contextmenu', event => {
    if (event.defaultPrevented || keepsNative(event)) return;
    for (let node = event.target; node; node = node === root ? null : node.parentElement) {
      for (const entry of entries) {
        if (entry.selector ? node === root || !node.matches?.(entry.selector) : node !== root) continue;
        const list = tidy(entry.items(node, event));
        if (!list.length) continue;
        event.preventDefault();
        popupMenu(node, list, byPointer(event) ? { x: event.clientX, y: event.clientY } : null);
        return;
      }
    }
  });
}
// Where Rubban has no menu a right-click does nothing: the web view's own offers Refresh, Save as and
// Print, and its Refresh reloads the whole app.
document.addEventListener('contextmenu', event => { if (!event.defaultPrevented && !keepsNative(event)) event.preventDefault(); });

// A menu (role=menu: row actions, Columns, the log dock's More) moves between its items with the
// arrow keys, Home and End, as a menu does everywhere else; Tab still works. Other popups (a field
// with its help) keep their keys.
document.addEventListener('keydown', event => {
  const menu = openMenu?.node;
  if (!menu || menu.getAttribute('role') !== 'menu' || !menu.contains(document.activeElement)) return;
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key) || event.altKey || event.ctrlKey || event.metaKey) return;
  const items = [...menu.querySelectorAll('button:not([disabled]), input:not([disabled])')];
  if (!items.length) return;
  const at = items.indexOf(document.activeElement);
  const next = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : (at + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
  event.preventDefault(); items[next].focus();
});
window.addEventListener('blur', closeMenus);

// ---- Tables: filter, sort, column chooser, multi-select, row menus, live row updates ---------
// Long lists are windowed: only the rows on screen (plus a margin) exist in the DOM, at a fixed
// row height, so a view with thousands of pods opens, scrolls and refreshes as fast as a short one.
const VIRTUAL_MIN = 120;
const OVERSCAN = 14;
const columnId = column => column.id || column.title;
function compareValues(a, b, descending) {
  const missingA = a === undefined || a === null || a === '' || Number.isNaN(a);
  const missingB = b === undefined || b === null || b === '' || Number.isNaN(b);
  if (missingA || missingB) return missingA === missingB ? 0 : missingA ? 1 : -1;
  const result = typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: 'base' });
  return descending ? -result : result;
}
// One scroll/resize listener serves every table on screen (windowing and column fitting).
const liveTables = new Set();
let windowFrame = 0;
function checkWindows() {
  windowFrame = 0;
  const now = Date.now();
  for (const entry of liveTables) {
    if (entry.root.isConnected) { entry.seen = true; entry.check(); }
    else if (entry.seen || now - entry.since > 15000) liveTables.delete(entry);
  }
}
const scheduleWindows = () => { if (!windowFrame) windowFrame = requestAnimationFrame(checkWindows); };
let measureContext = null;
function textWidth(text, font) {
  measureContext ||= document.createElement('canvas').getContext('2d');
  measureContext.font = font;
  return measureContext.measureText(text).width;
}
document.addEventListener('scroll', scheduleWindows, { capture: true, passive: true });
window.addEventListener('resize', scheduleWindows, { passive: true });

export function table(items, columns, onRow, options = {}) {
  const storeKey = options.id ? `rubban.table.${options.id}` : '';
  const saved = storeKey ? readStore(storeKey, {}) : {};
  let sortBy = saved.sortBy !== undefined ? saved.sortBy : options.sortBy || null;
  let sortDesc = saved.sortBy !== undefined ? Boolean(saved.sortDesc) : Boolean(options.sortDesc);
  if (sortBy && !columns.some(column => columnId(column) === sortBy && column.sort)) { sortBy = null; sortDesc = false; }
  const hidden = new Set(Array.isArray(saved.hidden) ? saved.hidden : columns.filter(column => column.hidden).map(columnId));
  const widthsById = Object.fromEntries(columns.map(column => [columnId(column), saved.widths?.[columnId(column)]])
    .filter(([, width]) => Number.isFinite(width) && width >= 48 && width <= 4096));
  let resizing = false;
  const keyed = Boolean(options.key);
  const keyOf = options.key || liveKey;
  const stampOf = options.stamp || liveStamp;
  const selectable = keyed && typeof options.bulk === 'function';
  const selection = new Map();
  let current = items; let pending = Boolean(options.pending);
  // { loaded, total } while a big list is still arriving (updatePartial): counts and select-all wait.
  let partial = null;
  let rowCache = new Map(); let lastFiltered = [];
  let virtual = false; let rowHeight = 33; let rendered = [0, 0];
  const searchCache = new WeakMap();
  const persist = () => { if (storeKey) writeStore(storeKey, { sortBy, sortDesc, hidden: [...hidden], widths: widthsById }); };
  const userColumns = () => columns.filter(column => column.locked || !hidden.has(columnId(column)));
  const visibleColumns = () => userColumns().filter(column => !fitHidden.has(columnId(column)));
  const searchOf = item => {
    if (item && typeof item === 'object' && searchCache.has(item)) return searchCache.get(item);
    const text = (options.searchText ? options.searchText(item) : `${item.metadata?.name || ''} ${item.metadata?.namespace || ''} ${JSON.stringify(item.metadata?.labels || {})}`).toLowerCase();
    if (item && typeof item === 'object') searchCache.set(item, text);
    return text;
  };
  const thead = el('thead'); const body = el('tbody');
  const tableNode = el('table', {}, thead, body);
  const scroller = el('div', { class: 'table-scroll' }, tableNode);
  const count = el('span', { class: 'table-count' });
  const bulkBar = el('div', { class: 'bulk-bar hidden' });
  let headCheck = null;

  function renderRow(item, cols, id) {
    const cells = [];
    let check = null;
    if (selectable) {
      check = el('input', { type: 'checkbox', 'aria-label': 'Select row', checked: selection.has(id), onclick: event => event.stopPropagation(), onchange: event => { if (event.target.checked) selection.set(id, item); else selection.delete(id); syncSelection(); } });
      cells.push(el('td', { class: 'check' }, check));
    }
    for (const column of cols) {
      let content;
      try { content = column.render(item); } catch { content = '—'; }
      // Long values may be cut to fit the column: the full text is the cell's tooltip.
      let title = column.tooltip ? column.tooltip(item) || '' : '';
      if (!title) { const text = typeof content === 'string' ? content : content?.textContent || ''; if (text.length > 16) title = text; }
      cells.push(el('td', { class: column.class || '', title }, content));
    }
    if (options.menu) {
      const trigger = el('button', { type: 'button', class: 'row-menu', 'aria-label': 'Actions', title: 'Actions', text: '⋮' });
      trigger.addEventListener('click', event => { event.stopPropagation(); popupMenu(trigger, options.menu(item)); });
      cells.push(el('td', { class: 'menu-col' }, trigger));
    }
    let tone = '';
    if (options.rowTone) { try { tone = options.rowTone(item) || ''; } catch { tone = ''; } }
    const tr = el('tr', { class: [onRow ? 'clickable' : '', tone ? `tone-${tone}` : ''].filter(Boolean).join(' '), ...(onRow ? { onclick: () => onRow(item), tabindex: '0', onkeydown: event => { if (event.key === 'Enter' && event.target === tr) onRow(item); } } : options.menu ? { tabindex: '0' } : {}) }, cells);
    tr._item = item; tr._check = check;
    return tr;
  }
  function sortTo(id, descending) { sortBy = id; sortDesc = descending; persist(); header(); rows(); }
  const resetWidth = id => { delete widthsById[id]; persist(); fitted = ''; fit(); };
  function header() {
    const cells = [];
    if (selectable) {
      headCheck = el('input', { type: 'checkbox', 'aria-label': 'Select all rows', onchange: event => { for (const item of lastFiltered) { const id = keyOf(item); if (event.target.checked) selection.set(id, item); else selection.delete(id); } syncSelection(); } });
      cells.push(el('th', { class: 'check' }, headCheck));
    }
    for (const column of visibleColumns()) {
      const id = columnId(column);
      const sorted = sortBy === id;
      const th = el('th', { class: ['resizable', column.class === 'num' ? 'num' : '', column.sort ? 'sortable' : '', sorted ? 'sorted' : ''].filter(Boolean).join(' '), title: column.help || (column.sort ? 'Sort by this column' : '') }, column.title, sorted ? el('span', { class: 'sort-arrow', text: sortDesc ? ' ▾' : ' ▴' }) : null);
      if (column.sort) th.setAttribute('aria-sort', sorted ? (sortDesc ? 'descending' : 'ascending') : 'none');
      th.append(resizeHandle(th, id, column.title || id));
      if (column.sort) {
        th.tabIndex = 0;
        th.addEventListener('click', event => {
          if (event.target.closest('.column-resize-handle')) return;
          if (!sorted) sortTo(id, Boolean(column.sortDesc)); else if (sortDesc === Boolean(column.sortDesc)) sortTo(id, !sortDesc); else sortTo(null, false);
        });
        th.addEventListener('keydown', event => { if ((event.key === 'Enter' || event.key === ' ') && event.target === th) { event.preventDefault(); th.click(); } });
      }
      th.dataset.column = id;
      cells.push(th);
    }
    if (options.menu) cells.push(el('th', { class: 'menu-col' }));
    keepFocus(thead, () => thead.replaceChildren(el('tr', {}, cells)));
    rowCache = new Map(); fitted = '';
  }
  // Checkbox state of the rendered rows and the select-all box.
  function syncRows() {
    for (const tr of body.children) if (tr._check) { const id = tr.dataset.key; tr._check.checked = selection.has(id); tr.classList.toggle('selected-row', selection.has(id)); }
    if (headCheck) { headCheck.checked = lastFiltered.length > 0 && selection.size >= lastFiltered.length && lastFiltered.every(item => selection.has(keyOf(item))); headCheck.indeterminate = !headCheck.checked && selection.size > 0 && lastFiltered.some(item => selection.has(keyOf(item))); headCheck.disabled = Boolean(partial); headCheck.title = partial ? 'Select all when the whole list has loaded' : ''; }
  }
  // Every live update comes by here. The bulk bar is drawn again only for another selection: a button
  // replaced between the press and the release of the mouse gets no click.
  let bulkFor = new Set();
  function syncSelection() {
    syncRows();
    if (selection.size === bulkFor.size && [...selection.keys()].every(id => bulkFor.has(id))) return;
    bulkFor = new Set(selection.keys());
    const size = selection.size;
    bulkBar.classList.toggle('hidden', !size);
    if (size) bulkBar.replaceChildren(el('span', { class: 'bulk-count', text: `${size} selected` }), options.bulk([...selection.values()], () => { selection.clear(); syncSelection(); }), button('Clear', () => { selection.clear(); syncSelection(); }, 'quiet compact'));
    else bulkBar.replaceChildren();
  }
  function sortItems(list) {
    if (!sortBy) return list;
    const column = columns.find(c => columnId(c) === sortBy);
    if (!column?.sort) return list;
    const pairs = list.map(item => { let value; try { value = column.sort(item); } catch { value = null; } return [value, item]; });
    pairs.sort((a, b) => compareValues(a[0], b[0], sortDesc));
    return pairs.map(pair => pair[1]);
  }
  // The part of the list on screen, in pixels from the top of the table body.
  function viewport() {
    if (!body.isConnected) return { offset: 0, height: window.innerHeight || 900 };
    let top = 0; let bottom = window.innerHeight;
    for (const box of [scroller, scroller.closest('main, #drawer-content, dialog, .dock')]) {
      if (!box) continue;
      const rect = box.getBoundingClientRect();
      top = Math.max(top, rect.top); bottom = Math.min(bottom, rect.bottom);
    }
    const bodyTop = body.getBoundingClientRect().top;
    return { offset: top - bodyTop, height: bottom - top };
  }
  const spacer = (height, colspan) => el('tr', { class: 'table-spacer', 'aria-hidden': 'true' }, el('td', { colspan, style: `height:${Math.max(0, Math.round(height))}px` }));
  function paint() {
    const filtered = lastFiltered;
    const cols = visibleColumns();
    const colspan = cols.length + (selectable ? 1 : 0) + (options.menu ? 1 : 0);
    let start = 0; let end = filtered.length;
    if (virtual) { const view = viewport(); [start, end] = windowRange({ count: filtered.length, rowHeight, offset: view.offset, height: view.height, overscan: OVERSCAN }); }
    rendered = [start, end];
    const trs = [];
    const nextCache = keyed ? new Map() : null;
    for (let index = start; index < end; index++) {
      const item = filtered[index];
      if (!keyed) { trs.push(renderRow(item, cols, '')); continue; }
      const id = keyOf(item); const stamp = stampOf(item);
      const cached = rowCache.get(id);
      const tr = cached && cached.stamp === stamp ? cached.tr : renderRow(item, cols, id);
      tr.dataset.key = id;
      nextCache.set(id, { stamp, tr });
      trs.push(tr);
    }
    if (keyed) rowCache = nextCache;
    // A windowed list holds only the rows on screen: say how many there are and where each one sits
    // (row 1 is the header), so a screen reader reads "row 12 of 2,001", not "row 3 of 40".
    if (virtual) { tableNode.setAttribute('aria-rowcount', String(filtered.length + 1)); thead.firstElementChild?.setAttribute('aria-rowindex', '1'); trs.forEach((tr, offset) => tr.setAttribute('aria-rowindex', String(start + offset + 2))); }
    // Re-inserting rows blurs whatever had focus in them; keep the keyboard on the same row (by key
    // when live data replaced the row) so a focused list survives live updates and scrolling.
    const focused = body.contains(document.activeElement) ? document.activeElement : null;
    // A row the arrow keys moved to may lose focus while the list repaints after its scroll.
    const focusedKey = focused?.closest('tr')?.dataset.key || (document.activeElement === document.body ? keyboardRow : '');
    // Put the rows in place without taking out the ones that stay: a focused row that is moved out
    // of the DOM and back loses focus, and the browser then scrolled the list by about a screen.
    const nodes = virtual ? [spacer(start * rowHeight, colspan), ...trs, spacer((filtered.length - end) * rowHeight, colspan)] : trs;
    const keep = new Set(nodes);
    for (const child of [...body.children]) if (!keep.has(child)) child.remove();
    nodes.forEach((node, index) => { if (body.children[index] !== node) body.insertBefore(node, body.children[index] || null); });
    if (focusedKey && document.activeElement !== focused) {
      const row = trs.find(tr => tr.dataset.key === focusedKey);
      const again = focused?.isConnected ? focused : (focused?.classList.contains('row-menu') && row?.querySelector('.row-menu')) || row;
      again?.focus({ preventScroll: true });
    }
    if (!filtered.length) {
      const needle = search.value.trim();
      body.append(el('tr', {}, el('td', { colspan }, el('div', { class: 'list-note', text: pending || partial ? 'Loading from your cluster…' : needle ? 'No results match this search.' : facet && current.length ? 'Nothing here matches this filter.' : options.empty || 'No resources found in this scope.' }))));
    }
    if (selectable) syncRows();
    if (trs.length && body.isConnected) { fit(); if (virtual && !calibrating) calibrate(trs); }
  }
  // Column widths: measured once from the rows on screen, then fixed, so scrolling a windowed list
  // never shifts columns; when the table is wider than its panel the long text columns are
  // narrowed (with an ellipsis) so every column stays visible.
  let fitted = '';
  function applyWidths(widths) {
    const cells = [...thead.rows[0].cells];
    widths.forEach((width, index) => {
      cells[index].style.width = `${width}px`;
      cells[index].querySelector('.column-resize-handle')?.setAttribute('aria-valuenow', String(Math.round(width)));
    });
    tableNode.style.tableLayout = 'fixed';
    tableNode.style.width = `${widths.reduce((sum, width) => sum + width, 0)}px`;
  }
  function resizeHandle(th, id, title) {
    const handle = el('span', { class: 'column-resize-handle', role: 'separator', tabindex: '0',
      'aria-orientation': 'vertical', 'aria-label': `Resize ${title}`, 'aria-valuemin': '48', 'aria-valuemax': '4096',
      title: 'Drag to resize. Double-click or press Home to reset. Arrow keys resize by 10px.' });
    const sizes = () => [...thead.rows[0].cells].map(cell => cell.getBoundingClientRect().width);
    const setWidth = (widths, width) => {
      widths[th.cellIndex] = Math.round(Math.max(48, Math.min(4096, width)));
      widthsById[id] = widths[th.cellIndex]; applyWidths(widths);
    };
    const reset = () => { resetWidth(id); handle.setAttribute('aria-valuenow', String(Math.round(th.getBoundingClientRect().width))); };
    handle.addEventListener('click', event => event.stopPropagation());
    handle.addEventListener('dblclick', event => { event.preventDefault(); event.stopPropagation(); reset(); });
    handle.addEventListener('focus', () => handle.setAttribute('aria-valuenow', String(Math.round(th.getBoundingClientRect().width))));
    handle.addEventListener('keydown', event => {
      if (!['ArrowLeft', 'ArrowRight', 'Home'].includes(event.key)) return;
      event.preventDefault(); event.stopPropagation();
      if (event.key === 'Home') { reset(); return; }
      const widths = sizes();
      setWidth(widths, widths[th.cellIndex] + (event.key === 'ArrowRight' ? 1 : -1) * (event.shiftKey ? 50 : 10));
      persist();
    });
    handle.addEventListener('pointerdown', event => {
      if (event.button !== 0) return;
      event.preventDefault(); event.stopPropagation();
      fit(); const widths = sizes(); const startWidth = widths[th.cellIndex]; const startX = event.clientX;
      resizing = true; document.documentElement.classList.add('resizing-columns');
      handle.setPointerCapture(event.pointerId);
      const move = next => { if (next.pointerId === event.pointerId) setWidth(widths, startWidth + next.clientX - startX); };
      const finish = next => {
        if (next.pointerId !== event.pointerId) return;
        handle.removeEventListener('pointermove', move); handle.removeEventListener('pointerup', finish);
        handle.removeEventListener('pointercancel', finish); handle.removeEventListener('lostpointercapture', finish);
        resizing = false; document.documentElement.classList.remove('resizing-columns'); persist();
      };
      handle.addEventListener('pointermove', move); handle.addEventListener('pointerup', finish);
      handle.addEventListener('pointercancel', finish); handle.addEventListener('lostpointercapture', finish);
    });
    return handle;
  }
  // Columns hidden for this panel width only (never saved): the least important give way so the
  // name and the status stay whole. The Columns menu says which, and can bring one back.
  const fitHidden = new Set(); const pinned = new Set(); const everFilled = new Set(); let chooser = null; let keyboardRow = '';
  const isProtected = column => column.keep || String(column.class || '').split(' ').includes('name') || ['name', 'status', 'state'].includes(columnId(column));
  const giveOf = column => (typeof column.give === 'function' ? column.give() : column.give);
  function refitRender(key) { header(); fitted = key; paint(); }
  function fit() {
    if (resizing) return;
    const head = thead.rows[0];
    const available = scroller.clientWidth;
    if (!head || !available) return;
    // Columns that fill in later (usage, volume fill) change what each column needs: which cells of
    // the first row are still empty is part of the key, so their arrival measures again.
    const first = [...body.children].find(row => !row.classList.contains('table-spacer') && row.cells.length > 1);
    if (first) visibleColumns().forEach((column, index) => { const text = first.cells[index + (selectable ? 1 : 0)]?.textContent.trim(); if (text && text !== '—') everFilled.add(columnId(column)); });
    const key = `${available}|${userColumns().length}|${virtual}|${[...pinned].join(',')}|${[...everFilled].sort().join(',')}`;
    if (key === fitted) return;
    fitted = key;
    if (fitHidden.size) { fitHidden.clear(); refitRender(key); syncChooser(); }
    // Natural (max-content) width of every column for the rows on screen.
    tableNode.style.tableLayout = ''; tableNode.style.width = 'max-content';
    for (const th of thead.rows[0].cells) th.style.width = '';
    const widths = [...thead.rows[0].cells].map(th => Math.ceil(th.getBoundingClientRect().width));
    tableNode.style.width = '';
    // A windowed list shows only some rows: widen the short columns (status, age, …) for longer
    // values elsewhere in the list, from the text of a sample of rows.
    if (virtual) widenForSample(widths);
    const total = widths.reduce((sum, width) => sum + width, 0);
    let cols = visibleColumns();
    const hasWidths = cols.some(column => widthsById[columnId(column)] !== undefined);
    if (total <= available && !virtual && !hasWidths) return;
    const offset = selectable ? 1 : 0;
    const headFont = getComputedStyle(thead.rows[0].cells[offset] || thead.rows[0]).font;
    const cells = widths.map((width, index) => {
      const column = cols[index - offset];
      if (!column) return { id: '', width, fixed: true };
      const id = columnId(column);
      return { id, width, label: Math.ceil(textWidth(column.title || '', headFont)) + 36, min: column.min ?? (String(column.class || '').split(' ').includes('usage') ? 76 : undefined), protect: isProtected(column), give: pinned.has(id) || widthsById[id] !== undefined ? undefined : giveOf(column) };
    });
    const plan = planColumns(cells, available);
    if (plan.hide.length) { for (const id of plan.hide) fitHidden.add(id); refitRender(key); syncChooser(); cols = visibleColumns(); }
    const planned = plan.widths;
    cols.forEach((column, index) => { const width = widthsById[columnId(column)]; if (width !== undefined) planned[index + offset] = width; });
    // Whole pixels; what rounding down frees goes to the name column.
    const whole = planned.map(Math.floor);
    const nameIndex = cols.findIndex(column => columnId(column) === 'name' || String(column.class || '').split(' ').includes('name'));
    const spare = available - whole.reduce((sum, width) => sum + width, 0);
    if (nameIndex >= 0 && spare > 0 && spare < 8) whole[nameIndex + offset] += spare;
    applyWidths(whole);
  }
  function widenForSample(widths) {
    const cols = visibleColumns(); const offset = selectable ? 1 : 0;
    const font = getComputedStyle(body.querySelector('td:not(.check)') || tableNode).font;
    const step = Math.max(1, Math.floor(lastFiltered.length / 400));
    cols.forEach((column, index) => {
      const cell = index + offset;
      // The name and the status are kept whole, so they are measured over the whole list too.
      const whole = isProtected(column) && !/\bwrap\b/.test(column.class || '');
      if (!whole && (widths[cell] > 120 || /\b(usage|wrap)\b/.test(column.class || ''))) return;
      let longest = '';
      for (let at = 0; at < lastFiltered.length; at += step) {
        let content; try { content = column.render(lastFiltered[at]); } catch { continue; }
        const text = typeof content === 'string' || typeof content === 'number' ? String(content) : content?.textContent || '';
        if (text.length > longest.length) longest = text;
      }
      if (longest) widths[cell] = Math.min(whole ? 360 : 180, Math.max(widths[cell], Math.ceil(textWidth(longest, font)) + 24));
    });
  }
  // Real row height (fonts, zoom) for the spacer sizes.
  let calibrating = false;
  function calibrate(trs) {
    const height = (trs.at(-1).getBoundingClientRect().bottom - trs[0].getBoundingClientRect().top) / trs.length;
    if (height > 12 && Math.abs(height - rowHeight) > 0.25) { rowHeight = height; calibrating = true; try { paint(); } finally { calibrating = false; } }
  }
  const entry = { root: null, since: Date.now(), seen: false, check: () => {
    // First attach, or the panel was resized: measure the columns again.
    if (rendered[1] > rendered[0] && scroller.clientWidth && !fitted.startsWith(`${scroller.clientWidth}|`)) fit();
    if (!virtual) return;
    const view = viewport(); const visible = windowRange({ count: lastFiltered.length, rowHeight, offset: view.offset, height: view.height, overscan: 0 });
    if (!covers(rendered, visible)) paint();
  } };
  liveTables.add(entry);
  // Health facets ("All · Healthy · Warning · Failing"): one click narrows a long list to what needs attention.
  // The chips are made once and live updates change their counts (see syncSelection).
  let facet = '';
  const facetChips = (options.facets ? [{ id: '', label: 'All' }, ...options.facets] : []).map(({ id, label, tone = '' }) => {
    const count = el('b');
    return { id, tone, count, node: el('button', { type: 'button', onclick: () => { facet = facet === id ? '' : id; rows(); } }, tone ? el('i', { class: `facet-dot ${tone}` }) : null, label, count) };
  });
  const facetBar = options.facets ? el('div', { class: 'facet-bar', role: 'group', 'aria-label': 'Filter by health' }, facetChips.map(chip => chip.node)) : null;
  function renderFacets() {
    if (!facetBar) return;
    // One pass when the facets say which one an item belongs to (classify); a test per facet otherwise.
    const classify = options.facets.classify;
    let counts = [];
    if (pending || partial) { /* Counted once the whole list is here. */ } else if (classify) {
      const byId = new Map();
      for (const item of current) { let id; try { id = classify(item); } catch { continue; } byId.set(id, (byId.get(id) || 0) + 1); }
      counts = options.facets.map(entry => byId.get(entry.id) || 0);
    } else counts = options.facets.map(entry => current.reduce((sum, item) => { try { return sum + (entry.test(item) ? 1 : 0); } catch { return sum; } }, 0));
    if (facet && !options.facets.some(entry => entry.id === facet)) facet = '';
    facetChips.forEach(({ id, tone, count, node }, index) => {
      const number = index ? counts[index - 1] : current.length;
      node.className = `facet${facet === id ? ' active' : ''}${tone ? ` facet-${tone}` : ''}${number === 0 && id && !partial ? ' empty' : ''}`;
      node.setAttribute('aria-pressed', String(facet === id));
      count.textContent = pending || partial ? '…' : number.toLocaleString();
    });
  }
  function rows(filter = search.value) {
    const needle = filter.toLowerCase().trim();
    const facetTest = facet ? options.facets.find(entry => entry.id === facet)?.test : null;
    const scoped = facetTest ? current.filter(item => { try { return facetTest(item); } catch { return false; } }) : current;
    renderFacets();
    const filtered = sortItems(needle ? scoped.filter(item => searchOf(item).includes(needle)) : scoped);
    lastFiltered = filtered;
    // Bulk actions apply only to rows the filter still shows.
    if (selectable && selection.size) { const shown = new Set(filtered.map(keyOf)); for (const id of [...selection.keys()]) if (!shown.has(id)) selection.delete(id); }
    virtual = filtered.length > VIRTUAL_MIN;
    tableNode.classList.toggle('virtual', virtual);
    paint();
    if (selectable) syncSelection();
    // Detached on first paint (the page is attached right after it is built): fix the window and fit
    // the columns then. A short list painted only while detached (Events from a kept feed, Helm
    // releases) was never fitted and scrolled sideways, hiding Count and Last seen at 1000 px.
    if (!body.isConnected) scheduleWindows();
    count.title = partial ? 'Still loading: health counts and select-all wait for the whole list.' : '';
    count.textContent = partial ? loadingText(partial) : pending ? '' : `${filtered.length.toLocaleString()}${needle || facetTest ? ` of ${current.length.toLocaleString()}` : ''} ${(needle || facetTest ? current.length : filtered.length) === 1 ? 'item' : 'items'}`;
  }
  const search = el('input', { class: 'table-search', type: 'search', placeholder: options.placeholder || 'Filter resources…', 'aria-label': 'Filter table', oninput: event => { rows(event.target.value); if (virtual) scroller.scrollTop = 0; } });
  const toolbarExtra = [];
  // The Columns button counts the columns the window has no room for.
  function syncChooser() {
    if (!chooser) return;
    chooser.textContent = fitHidden.size ? `Columns · ${fitHidden.size} hidden` : 'Columns';
    chooser.title = fitHidden.size ? `No room for ${columns.filter(column => fitHidden.has(columnId(column))).map(column => column.title).join(', ')} at this width. Widen the window, or pick columns here.` : 'Show or hide columns';
  }
  function showColumn(id, on) {
    if (on) { hidden.delete(id); if (fitHidden.has(id)) pinned.add(id); } else { hidden.add(id); pinned.delete(id); }
    persist(); header(); rows();
  }
  function chooseColumns() {
    popupMenu(chooser, [{ heading: 'Columns' }, ...columns.filter(column => !column.locked).map(column => {
      const id = columnId(column); const squeezed = fitHidden.has(id);
      // A column hidden to fit the window is unticked and says so; ticking it keeps it for this view.
      return { checkbox: true, label: squeezed ? `${column.title || column.id} · hidden to fit` : column.title || column.id, checked: !hidden.has(id) && !squeezed, onChange: on => showColumn(id, on) };
    })]);
  }
  if (options.id && columns.length > 3) {
    chooser = el('button', { type: 'button', class: 'quiet compact column-chooser', title: 'Show or hide columns', text: 'Columns' });
    chooser.addEventListener('click', event => { event.stopPropagation(); chooseColumns(); });
    toolbarExtra.push(chooser);
  }
  const root = el('section', { class: 'panel table-panel' },
    el('div', { class: 'table-toolbar' }, search, facetBar, bulkBar, el('div', { class: 'actions' }, count, options.extra, toolbarExtra)),
    scroller);
  entry.root = root;
  // Live tables: replace the item set; only rows whose stamp changed are rendered again.
  root.update = next => {
    pending = false; partial = null; current = next;
    if (selection.size) { const present = new Set(next.map(keyOf)); for (const id of [...selection.keys()]) if (!present.has(id)) selection.delete(id); }
    rows();
  };
  // The rows received so far of a list still arriving; the next update() replaces them all.
  root.updatePartial = (next, progress) => { pending = false; partial = progress; current = next; rows(); };
  // Re-render the rows on screen (ages and other time-based text).
  root.refresh = () => { rowCache = new Map(); paint(); };
  root.items = () => current;
  // Shows only the rows that match, as if typed into the filter box; '' shows them all again.
  root.filter = text => { search.value = text; rows(); if (virtual) scroller.scrollTop = 0; };
  // Right-click: a row has the menu of its ⋮ (menu(item, cell), with the cell under the pointer), a column
  // its sorting and width, and the rest of the panel what goes for the whole list.
  if (options.menu) contextMenu(body, 'tr', (tr, event) => tr._item !== undefined && options.menu(tr._item, event.target.closest('td')));
  contextMenu(root, 'th[data-column]', th => {
    const column = columns.find(entry => columnId(entry) === th.dataset.column);
    if (!column) return null;
    const id = th.dataset.column;
    return columnMenu({ title: column.title, sortable: Boolean(column.sort), sorted: sortBy === id ? (sortDesc ? 'descending' : 'ascending') : '', hideable: Boolean(chooser) && !column.locked, resized: widthsById[id] !== undefined, chooser: Boolean(chooser) },
      { sort: descending => sortTo(id, descending), hide: () => showColumn(id, false), reset: () => resetWidth(id), choose: chooseColumns });
  });
  contextMenu(root, '', (node, event) => (event.target.closest('tr')?._item !== undefined ? null
    : listMenu({ refresh: Boolean(hooks.refreshView && root.closest('#main')), filtered: Boolean(search.value.trim() || facet), chooser: Boolean(chooser) },
      { refresh: () => hooks.refreshView(), clear: () => { facet = ''; root.filter(''); }, choose: chooseColumns })));
  // ↑ ↓ PageUp PageDown Home End move the keyboard between rows, only while a row has focus. A
  // windowed list scrolls first so the target row exists.
  body.addEventListener('focusout', event => { if (event.relatedTarget && !body.contains(event.relatedTarget)) keyboardRow = ''; });
  body.addEventListener('keydown', event => {
    const tr = event.target;
    if (!(tr instanceof HTMLTableRowElement) || tr.tabIndex < 0 || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const live = [...body.children].filter(row => !row.classList.contains('table-spacer'));
    const index = keyed && tr.dataset.key ? lastFiltered.findIndex(item => keyOf(item) === tr.dataset.key) : rendered[0] + live.indexOf(tr);
    if (index < 0) return;
    const page = Math.max(1, Math.floor(viewport().height / rowHeight) - 1);
    const target = rowTarget(event.key, index, lastFiltered.length, page);
    if (target === null) return;
    event.preventDefault();
    // Live updates may reorder the list while it scrolls: follow the target row by its key.
    const wanted = keyed ? keyOf(lastFiltered[target]) : '';
    const rendered_ = () => [...body.children].filter(row => !row.classList.contains('table-spacer'));
    const find = () => (keyed ? rendered_().find(row => row.dataset.key === wanted) : rendered_()[target - rendered[0]]);
    const scrollBox = () => (scroller.scrollHeight > scroller.clientHeight ? scroller : scroller.closest('main, #drawer-content, dialog, .dock') || scroller);
    // Scroll only the list's own box (scrollIntoView would also move the page around it), keeping the
    // row clear of the sticky header.
    const land = next => {
      keyboardRow = next.dataset.key || '';
      next.focus({ preventScroll: true });
      const box = scrollBox(); const row = next.getBoundingClientRect(); const view = box.getBoundingClientRect();
      const top = view.top + (thead.getBoundingClientRect().height || 0);
      if (row.top < top) box.scrollTop -= top - row.top; else if (row.bottom > view.bottom) box.scrollTop += row.bottom - view.bottom;
    };
    const attempt = tries => {
      const next = find();
      if (next) { land(next); return; }
      if (!virtual || !tries) return;
      // Not rendered yet: scroll to it, let the window follow the scroll, then try again.
      const at = keyed ? lastFiltered.findIndex(item => keyOf(item) === wanted) : target;
      if (at < 0) return;
      const box = scrollBox();
      box.scrollTop += body.getBoundingClientRect().top + at * rowHeight - box.getBoundingClientRect().top - box.clientHeight / 2;
      paint();
      requestAnimationFrame(() => attempt(tries - 1));
    };
    attempt(3);
  });
  header(); rows();
  return root;
}

// ---- Layout primitives ------------------------------------------------------------------------
export function page(title, description, controls) { const root = el('div'); root.append(el('div', { class: 'page-heading' }, el('div', {}, el('h1', { text: title }), el('p', { text: description })), controls)); return root; }
export function panel(title, content, trailing) { return el('section', { class: 'panel' }, title ? el('div', { class: 'panel-heading' }, title, trailing) : null, el('div', { class: 'panel-body' }, content)); }
export function empty(title, description, action, icon = '◈') { return el('div', { class: 'empty-state' }, el('div', { class: 'empty-icon', text: icon }), el('h2', { text: title }), el('p', { text: description }), action); }
// retry: what Try again does; the page is drawn again unless something else failed (the details).
export function displayError(error, title = '', { context = hooks.labelFor?.(error?.context || state.context) || error?.context || state.context, retry = () => hooks.render?.() } = {}) {
  // Plain words first, the raw message under "Technical details"; the next step is a button.
  const explained = explainError(error, { context });
  const buttons = [button('Try again', retry, 'primary compact')];
  if (explained.kind === 'forbidden') buttons.push(button('Check my access', () => hooks.showAccess?.(), 'compact'));
  // The cluster whose sign-in failed, which the server names when one request reads two (Compare).
  const signInContext = error?.context || state.context;
  if (explained.kind === 'auth' && signInContext) buttons.push(button('Sign in again', () => hooks.signIn?.(signInContext), 'compact'));
  if (['unreachable', 'dns', 'timeout', 'tls', 'auth', 'nocredentials'].includes(explained.kind)) buttons.push(button('Switch cluster', () => hooks.openSwitcher?.(), 'compact'));
  const code = text => String(text).split(/(`[^`]+`)/).map(part => (part.startsWith('`') && part.endsWith('`') ? el('code', { text: part.slice(1, -1) }) : part));
  return el('div', { class: `empty-state error-state ${explained.kind}` }, el('div', { class: 'empty-icon', text: explained.kind === 'forbidden' ? '⊘' : '⚠' }),
    el('h2', { text: explained.kind === 'other' && title ? title : explained.title }), el('p', { text: explained.text }),
    explained.hints.length ? el('ul', { class: 'error-hints' }, explained.hints.map(hint => el('li', {}, code(hint)))) : null,
    el('div', { class: 'actions' }, buttons),
    explained.detail ? el('details', { class: 'error-detail' }, el('summary', { text: 'Technical details' }), el('pre', { text: explained.detail })) : null);
}
// Definition list; rows with empty values are omitted, values may be nodes.
export function dl(pairs) {
  const node = el('dl', { class: 'definition' });
  for (const [label, value] of pairs) {
    if (value === undefined || value === null || value === '' || (Array.isArray(value) && !value.length)) continue;
    node.append(el('dt', { text: label }), el('dd', {}, value instanceof Node || Array.isArray(value) ? value : String(value)));
  }
  return node;
}
export function link(text, onClick, title = '') { return el('a', { href: '#', class: 'link', title, onclick: event => { event.preventDefault(); event.stopPropagation(); onClick(); } }, text); }
// label: these are an object's own labels, by which its list can be filtered.
export function chips(map, { empty: emptyText = '', label = false } = {}) {
  const entries = Object.entries(map || {});
  if (!entries.length) return emptyText ? el('span', { class: 'muted', text: emptyText }) : '';
  return el('div', { class: 'tags' }, entries.map(([key, value]) => Object.assign(el('span', { class: 'chip', title: `${key}=${value}` }, `${key}${value !== '' && value !== undefined ? `=${value}` : ''}`), { _pair: [key, value], _label: label })));
}
export function copyButton(text, label = 'Copy') { return button(label, task(async event => { event?.stopPropagation?.(); await navigator.clipboard.writeText(typeof text === 'function' ? text() : text); toast('Copied to clipboard.'); }), 'quiet compact'); }
export function download(filename, text, type = 'text/plain') {
  // The desktop shell shows a native Save dialog; the web build downloads a Blob.
  if (globalThis.rubbanDesktop?.saveFile) {
    globalThis.rubbanDesktop.saveFile(filename, text).then(saved => { if (saved) toast('File saved.'); }, error => toast(error.message, true));
    return;
  }
  const url = URL.createObjectURL(new Blob([text], { type: `${type};charset=utf-8` }));
  const anchor = el('a', { href: url, download: filename }); document.body.append(anchor); anchor.click(); anchor.remove();
  setTimeout(() => URL.revokeObjectURL(url), 5000);
}
// Collapsible section used in detail drawers.
export function section(title, content, { open = true, trailing } = {}) {
  const details = el('details', { class: 'detail-section', ...(open ? { open: '' } : {}) }, el('summary', {}, el('span', { text: title }), trailing ? el('span', { class: 'summary-trailing' }, trailing) : null), el('div', { class: 'detail-section-body' }, content));
  return details;
}

// ---- Forms and dialogs ------------------------------------------------------------------------
export function field(spec) {
  const id = `field-${Math.random().toString(36).slice(2)}`;
  let input;
  if (spec.options) { input = el('select', { id, name: spec.name, required: spec.required }); for (const option of spec.options) input.append(el('option', { value: typeof option === 'string' ? option : option.value, text: typeof option === 'string' ? option : option.label })); if (spec.value !== undefined) input.value = spec.value; }
  else if (spec.type === 'textarea') input = el('textarea', { id, name: spec.name, required: spec.required, placeholder: spec.placeholder || '', rows: spec.rows || 5, value: spec.value || '', class: spec.editor ? 'editor' : '' });
  else input = el('input', { id, name: spec.name, type: spec.type || 'text', required: spec.required, placeholder: spec.placeholder || '', value: spec.value ?? '', ...(spec.min !== undefined ? { min: spec.min } : {}), ...(spec.max !== undefined ? { max: spec.max } : {}), autocomplete: spec.type === 'password' ? 'new-password' : 'off' });
  return el('div', { class: `field${spec.full ? ' full' : ''}` }, el('label', { for: id, text: spec.label }), input, spec.help ? el('small', { text: spec.help }) : null);
}
export function makeForm(specs, submitLabel, submit, extra = {}) {
  const form = el('form'); const result = output(''); result.setAttribute('role', 'status'); const status = el('span', { class: 'form-status' }); const submitButton = el('button', { type: 'submit', class: extra.danger ? 'danger' : 'primary', text: submitLabel });
  form.append(el('div', { class: 'form-grid' }, specs.map(field)), el('div', { class: 'form-actions' }, status, submitButton), result);
  form.addEventListener('submit', async event => { event.preventDefault(); const values = Object.fromEntries(new FormData(form)); if (extra.confirm && !await confirmAction(extra.confirm, extra.target || values.name || submitLabel, { destructive: typeof extra.destructive === 'function' ? Boolean(extra.destructive(values)) : Boolean(extra.destructive), context: extra.context })) return; submitButton.disabled = true; status.textContent = 'Working…'; result.textContent = ''; result.classList.remove('error'); status.classList.remove('bad-text'); try { const response = await submit(values); result.textContent = typeof response === 'string' ? response : response?.output || JSON.stringify(response, null, 2); status.textContent = 'Completed'; extra.after?.(response, values); } catch (error) { status.textContent = 'Failed'; status.classList.add('bad-text'); result.textContent = error.message; result.classList.add('error'); } finally { submitButton.disabled = false; } });
  return form;
}
// Actions execute directly. Keep the shared async hook so existing action handlers and forms
// follow the same policy without creating a confirmation dialog.
// No confirmation dialogs, with one opt-in exception: destructive actions on a cluster tagged
// "production" ask for the resource name to be typed once.
export async function confirmAction(message, resourceName, { destructive = false, context } = {}) {
  if (!destructive || !resourceName || hooks.clusterEnv?.(context) !== 'production') return true;
  return new Promise(resolve => {
    const dialog = el('dialog', { class: 'guard-dialog', 'aria-label': 'Confirm destructive action' });
    const input = el('input', { 'aria-label': `Type ${resourceName} to confirm`, autocomplete: 'off', placeholder: resourceName });
    const confirm = el('button', { type: 'submit', class: 'danger', disabled: true }, 'Confirm');
    const finish = value => { dialog.remove(); resolve(value); };
    input.addEventListener('input', () => { confirm.disabled = input.value !== resourceName; });
    const form = el('form', { method: 'dialog' }, el('div', { class: 'page-heading' }, el('div', {}, el('h2', { text: 'Production cluster' }), el('p', { text: message }))), el('div', { class: 'field' }, el('label', { text: `Type ${resourceName} to continue` }), input), el('div', { class: 'form-actions' }, el('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'), confirm));
    form.addEventListener('submit', event => { event.preventDefault(); if (input.value === resourceName) { dialog.close('confirmed'); } });
    dialog.addEventListener('close', () => finish(dialog.returnValue === 'confirmed'));
    dialog.append(form); document.body.append(dialog); dialog.showModal(); input.focus();
  });
}
export function modal(title, description, content) {
  const dialog = $('#action-dialog');
  const close = button('×', () => dialog.close(), 'icon-button'); close.setAttribute('aria-label', 'Close dialog');
  $('#action-content').replaceChildren(el('div', { class: 'page-heading' }, el('div', {}, el('h2', { id: 'action-dialog-title', text: title }), el('p', { text: description })), close), content);
  dialog.setAttribute('aria-labelledby', 'action-dialog-title');
  if (!dialog.open) {
    // The browser gives the keyboard back to the node it came from; live data may have replaced that.
    const back = returnTo(document.activeElement);
    dialog.addEventListener('close', () => { if (document.activeElement === document.body || dialog.contains(document.activeElement)) back(); }, { once: true });
    dialog.showModal();
  }
  dialog.querySelector('input:not([type="hidden"]):not(:disabled), select:not(:disabled), textarea:not(:disabled), button[type="submit"]')?.focus();
}
