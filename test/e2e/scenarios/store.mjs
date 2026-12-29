// What the page remembers lives in the data folder (ui-state.json), not in one browser:
// - fold the sidebar, hide a column of Pods and open two tabs, then start a browser with a new
//   profile (what a new port or a cleared web view amounts to): all three are back;
// - two browsers on one Rubban keep each other's choices and preferences;
// - a change made in the moment of a reload is kept, and one the server could not take is sent again;
// - the page opens, with the browser's own copy, when the saved state answers an error or nothing, and
//   a browser that has no copy does not put its defaults over what it could not read;
// - the saved theme is on the page before its first paint.
import { sleep } from '../cdp.mjs';

const PODS = 'rubban.table.resource:pods';

async function remembers(page, tools) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[store] ${text}`);
  const read = async path => (await fetch(tools.url + path, { headers: { 'X-Rubban-Token': tools.token } })).json();
  const saved = async () => (await read('api/ui-state')).values;
  const until = async (what, test, seconds = 5) => {
    for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(100)) if (await test()) return true;
    fail(`${what} within ${seconds} s`); return false;
  };
  const palette = async (p, text) => { await p.press('Control+k'); await p.waitFor('#command-search'); await p.type('#command-search', text); await sleep(400); await p.press('Enter'); };
  const ready = p => p.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 20000 });
  const open = async p => { await p.goto(tools.url); await ready(p); };
  const rows = p => p.waitForFunction(`document.querySelectorAll('#main tbody tr').length > 1`, { timeout: 15000 });
  const folded = p => p.eval(`document.querySelector('#app').classList.contains('sidebar-collapsed')`);
  const tabs = async p => JSON.stringify(await p.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].map(tab => tab.innerText.replace(/[×\\s]+/g, ' ').trim())`));
  const columns = p => p.eval(`[...document.querySelectorAll('#main thead th')].map(th => th.innerText.replace(/[▾▴]/g, '').trim().toLowerCase()).filter(Boolean)`);
  const toggleColumn = async (p, name) => {
    await p.click('#main .column-chooser');
    const found = await p.eval(`(() => { const item = [...document.querySelectorAll('.popup-menu .menu-item')].find(item => item.innerText.trim() === ${JSON.stringify(name)}); item?.click(); return Boolean(item); })()`);
    if (!found) fail(`the Columns menu has no ${name}`);
    await p.press('Escape');
  };

  // Two tabs beside the Overview, a hidden column, the sidebar folded.
  await palette(page, 'Nodes'); await rows(page);
  await page.eval(`[...document.querySelectorAll('#navigation .nav-item')].find(item => item.innerText.trim() === 'Workloads').click()`);
  await page.eval(`[...document.querySelectorAll('#navigation .nav-item')].find(item => item.innerText.trim() === 'Pods').dispatchEvent(new MouseEvent('click', { ctrlKey: true, bubbles: true }))`);
  await rows(page);
  if (!(await columns(page)).includes('restarts')) fail(`Pods has no Restarts column to hide: ${(await columns(page)).join(', ')}`);
  await toggleColumn(page, 'Restarts');
  await page.press('Control+b');
  const opened = await tabs(page);
  if (JSON.parse(opened).length !== 3 || !await folded(page)) fail(`before the second browser: tabs ${opened}, folded ${await folded(page)}`);
  await until('the choices did not reach the data folder', async () => { const values = await saved(); return values['rubban.sidebarCollapsed'] === true && values[PODS]?.hidden?.includes('restarts') && values['rubban.tabs']?.tabs?.length === 3; });
  await until('saved choices are still marked as not saved', () => page.eval(`localStorage.getItem('rubban.store.pending') === null`));

  const second = await tools.launch();
  try {
    const other = await tools.open(second, { choose: false });
    await rows(other);
    if (await folded(other)) done.push('new profile: the sidebar is folded'); else fail('a new profile shows the sidebar unfolded');
    if (await tabs(other) === opened) done.push('the three tabs are back'); else fail(`a new profile has the tabs ${await tabs(other)}, not ${opened}`);
    const after = await columns(other);
    if (after.includes('node') && !after.includes('restarts')) done.push('the hidden column stays hidden'); else fail(`Pods in a new profile has the columns ${after.join(', ')}`);

    // Both stay open, and each changes something the other has not heard of.
    await other.eval(`document.querySelector('#pin-context').click()`); // out of sight in the folded sidebar
    await until('the pin was not saved', async () => (await read('api/preferences')).favoriteContexts?.length === 1);
    await palette(page, 'theme dark');
    await until('the theme was not saved', async () => (await read('api/preferences')).theme === 'dark');
    await page.press('Control+b');
    await toggleColumn(other, 'Node');
    await until('one browser took back the other\'s choice', async () => { const values = await saved(); return values['rubban.sidebarCollapsed'] === false && values[PODS]?.hidden?.includes('node'); });
    const both = await read('api/preferences');
    if (both.favoriteContexts?.length === 1 && both.theme === 'dark' && both.tourCompletedVersion) done.push('two browsers keep each other\'s choices and preferences'); else fail(`one browser took back what the other saved: ${JSON.stringify(both)}`);
    for (const p of other.problems().exceptions) fail(`new profile: exception ${p.text.split('\n')[0]}`);
  } finally { await second.close(); }

  await page.press('Control+b');
  await page.send('Page.reload'); await sleep(300); await ready(page);
  if (await folded(page)) done.push('a change made in the moment of a reload is kept'); else fail('the sidebar was folded, the page reloaded at once, and it is unfolded');

  // The system is light and the saved theme dark: it must be there before anything is painted.
  await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `new MutationObserver(() => { if (document.documentElement?.dataset.theme) window.__themeAt ??= performance.now(); }).observe(document, { attributes: true, subtree: true, attributeFilter: ['data-theme'] });` });
  await open(page);
  const at = await page.eval(`({ theme: window.__themeAt, paint: performance.getEntriesByName('first-paint')[0]?.startTime })`);
  if (at.theme <= at.paint) done.push('the saved theme comes before the first paint'); else fail(`the saved theme came at ${at.theme} ms, the first paint at ${at.paint} ms`);
  // A new port has no copy of the theme: it comes with the preferences, not after kubectl listed the contexts.
  await page.eval(`localStorage.removeItem('rubban.theme')`);
  await open(page);
  const fresh = await page.eval(`({ theme: window.__themeAt, contexts: performance.getEntriesByName(location.origin + '/api/contexts')[0]?.responseEnd })`);
  if (fresh.theme < fresh.contexts) done.push('without a copy of it the theme comes with the preferences'); else fail(`on a new port the theme came at ${fresh.theme} ms, after the contexts at ${fresh.contexts} ms`);

  // The saved state answers an error, then not at all.
  const breakable = async p => {
    let how = '';
    p.c.on(p.s, 'Fetch.requestPaused', ({ requestId, request }) => {
      if (how === 'error') p.send('Fetch.fulfillRequest', { requestId, responseCode: 500, body: Buffer.from('{"error":"disk"}').toString('base64') }).catch(() => {});
      else if (how !== 'silence' || request.method !== 'GET') p.send('Fetch.continueRequest', { requestId }).catch(() => {});
    });
    await p.send('Fetch.enable', { patterns: [{ urlPattern: '*/api/ui-state' }] });
    return value => { how = value; };
  };
  const breakSaved = await breakable(page);
  for (const how of ['error', 'silence']) {
    breakSaved(how);
    const started = Date.now(); await open(page); const seconds = (Date.now() - started) / 1000;
    if (await tabs(page) !== opened || !await folded(page)) fail(`with ${how} from the saved state the page opened with the tabs ${await tabs(page)}, folded ${await folded(page)}`);
    else if (seconds > 10) fail(`with ${how} from the saved state the page took ${seconds} s to open`);
    else done.push(`it opens with ${how} from the saved state`);
  }
  breakSaved('error');
  await page.press('Control+b'); await sleep(1000);
  if (!await page.eval(`localStorage.getItem('rubban.store.pending')?.includes('rubban.sidebarCollapsed')`)) fail('a change the server did not take is not marked in the browser');
  breakSaved('');
  if (await until('a change the server did not take was not sent again', async () => (await saved())['rubban.sidebarCollapsed'] === false, 15)) done.push('a save that failed is sent again');
  await page.send('Fetch.disable');

  await page.press('Control+b');
  await until('the sidebar\'s last change did not reach the data folder', async () => (await saved())['rubban.sidebarCollapsed'] === true);
  const kept = JSON.stringify(await saved());
  const third = await tools.launch();
  try {
    const stranger = await third.newPage(); const breakRead = await breakable(stranger);
    breakRead('error'); await open(stranger); breakRead(''); await sleep(2500);
    const now = JSON.stringify(await saved());
    if (now === kept) done.push('a new profile that could not read the saved state leaves it alone'); else fail(`a new profile that could not read the saved state wrote its defaults over it: ${now.slice(0, 400)}`);
  } finally { await third.close(); }
  return { failures, done };
}

export const scenarios = [{ name: 'store', run: remembers }];
