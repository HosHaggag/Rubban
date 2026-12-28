// What the scenarios do with a page again and again: find an element by its words, open a view and
// an object's details, and wait until something is so.
import { sleep } from './cdp.mjs';

let marks = 0;

export function drive(page) {
  // A selector for the first element on screen that matches `sel` and whose text is `text` (or
  // matches it, for a RegExp), so a real click can go to it.
  async function find(sel, text, { timeout = 8000 } = {}) {
    const id = `m${++marks}`;
    const test = text instanceof RegExp ? `${text}.test(node.textContent.trim())` : `node.textContent.trim() === ${JSON.stringify(text)}`;
    const js = `(() => { const node = [...document.querySelectorAll(${JSON.stringify(sel)})].find(node => ${test} && node.getClientRects().length); if (!node) return false; node.dataset.e2e = '${id}'; return true; })()`;
    for (const end = Date.now() + timeout; !(await page.eval(js));) {
      if (Date.now() > end) throw new Error(`no ${sel} that says ${text}`);
      await sleep(100);
    }
    return `[data-e2e="${id}"]`;
  }
  const click = async (sel, text, options) => page.click(await find(sel, text, options));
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
  const drawerShows = name => page.waitForFunction(`!document.querySelector('#drawer').classList.contains('hidden') && document.querySelector('#drawer-name').textContent === ${JSON.stringify(name)} && !!document.querySelector('#drawer-content .detail-tabs')`);
  const toasts = () => page.eval(`[...document.querySelectorAll('#toast-region .toast')].map(node => node.dataset.message)`);
  const clearToasts = () => page.eval(`document.querySelectorAll('#toast-region .toast').forEach(node => node.remove())`);
  return { find, click, until, openView, openDetails, drawerShows, toasts, clearToasts };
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
