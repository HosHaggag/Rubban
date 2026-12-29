// What the scenarios do with a page again and again: find an element by its words, open a view and
// an object's details, and wait until something is so.
import { sleep } from './cdp.mjs';

let marks = 0;

export function drive(page) {
  // Waits for the first element on screen that matches `sel` and whose text is `text` (or matches it, for a
  // RegExp), and answers `then` of it, in one go: live updates may replace the element a moment later.
  async function on(sel, text, then, timeout = 8000) {
    const test = text instanceof RegExp ? `${text}.test(node.textContent.trim())` : `node.textContent.trim() === ${JSON.stringify(text)}`;
    const js = `(() => { const node = [...document.querySelectorAll(${JSON.stringify(sel)})].find(node => ${test} && node.getClientRects().length); return node ? (${then})(node) : null; })()`;
    for (const end = Date.now() + timeout; ;) {
      const answer = await page.eval(js); if (answer) return answer;
      if (Date.now() > end) throw new Error(`no ${sel} that says ${text}`);
      await sleep(100);
    }
  }
  // A selector for that element, for what takes one.
  const find = (sel, text, { timeout } = {}) => { const id = `m${++marks}`; return on(sel, text, `node => { node.dataset.e2e = '${id}'; return '[data-e2e="${id}"]'; }`, timeout); };
  // A real click on it.
  async function click(sel, text, { timeout, button } = {}) {
    const { x, y } = await on(sel, text, `node => { node.scrollIntoView({ block: 'nearest', inline: 'nearest' }); const box = node.getBoundingClientRect(); return { x: box.left + box.width / 2, y: box.top + box.height / 2 }; }`, timeout);
    await page.mouse(x, y, { button });
  }
  // Reads until `ok` accepts the answer, and returns the last one either way.
  async function until(read, ok, { timeout = 8000 } = {}) {
    for (const end = Date.now() + timeout; ;) {
      const value = await read();
      if (ok(value) || Date.now() > end) return value;
      await sleep(150);
    }
  }
  // Ctrl+K, then the view with exactly this title.
  async function openView(title) {
    await page.press('Control+k'); await page.waitFor('#command-search');
    await page.type('#command-search', title);
    await click('#command-results .command-option > span', title);
    await page.waitForFunction(`!document.querySelector('#command-dialog').open`);
  }
  // The details of one object, opened from its own list.
  async function openDetails(view, name) {
    await openView(view);
    await page.waitForFunction(`document.querySelector('#main h1')?.textContent === ${JSON.stringify(view)}`);
    await page.type('#main input.table-search', name, { clear: true });
    await click('#main tbody td.name', name);
    await drawerShows(name);
  }
  // The sidebar entry of an add-on's view, as a selector, with the groups around it opened.
  async function addonEntry(addon, section, resource = '') {
    for (const group of ['addons', `addon:${addon}`]) {
      const closed = `#navigation [data-group="${group}"][aria-expanded="false"]`;
      if (await page.count(closed)) { await page.click(closed); await page.waitForFunction(`!document.querySelector(${JSON.stringify(closed)})`); }
    }
    const entry = `#navigation .nav-children [data-section="${section}"]${resource ? `[data-resource="${resource}"]` : ''}`;
    await page.waitFor(entry);
    return entry;
  }
  const drawerShows = name => page.waitForFunction(`!document.querySelector('#drawer').classList.contains('hidden') && document.querySelector('#drawer-name').textContent === ${JSON.stringify(name)} && !!document.querySelector('#drawer-content .detail-tabs')`);
  const toasts = () => page.eval(`[...document.querySelectorAll('#toast-region .toast')].map(node => node.dataset.message)`);
  const clearToasts = () => page.eval(`document.querySelectorAll('#toast-region .toast').forEach(node => node.remove())`);
  return { find, click, until, openView, openDetails, addonEntry, drawerShows, toasts, clearToasts };
}

// Reads and writes objects on the fake API server itself, past Rubban. `path` is the object's or its collection's.
export function cluster(apiUrl) {
  const send = async (method, path, body, type = 'application/json') => {
    const res = await fetch(apiUrl + path, { method, headers: body ? { 'Content-Type': type } : {}, body: body ? JSON.stringify(body) : undefined });
    if (!res.ok) throw new Error(`${method} ${path}: HTTP ${res.status} ${(await res.text()).slice(0, 200)}`);
    return res.json();
  };
  return { get: path => send('GET', path), create: (path, object) => send('POST', path, object), patch: (path, patch) => send('PATCH', path, patch, 'application/merge-patch+json'), remove: path => send('DELETE', path) };
}
