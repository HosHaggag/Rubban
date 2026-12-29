// The page in a small window: 900x600, 800x560 with the sidebar open, 640x480, and 540x480, the least the
// desktop window can be made on a laptop's screen. Nothing the user needs may be cut off, covered or out of
// reach.
import { sleep } from '../cdp.mjs';

const SIZES = [{ width: 900, height: 600 }, { width: 800, height: 560 }, { width: 640, height: 480 }, { width: 540, height: 480 }];
const NARROW = 760; // the sidebar folds by itself from here down

// What keeps an element from being used, or "": outside the window, or something else in front of its middle.
const REACH = `(node => {
  if (!node) return 'missing';
  const box = node.getBoundingClientRect(); const at = [box.left, box.top, box.right, box.bottom].map(Math.round).join(' ');
  if (!box.width || !box.height || getComputedStyle(node).visibility === 'hidden') return 'hidden';
  if (box.left < 0 || box.top < 0 || box.right > innerWidth + 0.5 || box.bottom > innerHeight + 0.5) return 'outside the window (' + at + ')';
  const front = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
  return node.contains(front) ? '' : 'covered by ' + (front ? front.tagName + '#' + front.id + '.' + front.className : 'nothing');
})`;

async function run(page) {
  const failures = []; const done = []; let size = '';
  const fail = text => failures.push(`[small ${size}] ${text}`);
  const step = async (label, check) => { try { const before = failures.length; await check(); if (failures.length === before) done.push(`${label} at ${size}`); } catch (error) { fail(`${label}: ${error.message}`); } };
  const reach = selector => page.eval(`${REACH}(document.querySelector(${JSON.stringify(selector)}))`);
  const expectReach = async (selector, what) => { const why = await reach(selector); if (why) fail(`${what} is ${why}`); };
  const press = selector => page.eval(`document.querySelector(${JSON.stringify(selector)}).click()`);
  const stored = key => page.eval(`(async () => { const { readStore } = await import('/kit.js'); return readStore(${JSON.stringify(key)}, null); })()`);
  const folded = () => page.eval(`document.querySelector('#app').classList.contains('sidebar-collapsed')`);
  const resize = async ({ width, height }) => { await page.send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false }); size = `${width}x${height}`; await sleep(400); };
  const openView = async (section, resource) => { await page.eval(`(async () => { const { hooks } = await import('/kit.js'); hooks.openView(${JSON.stringify(section)}, ${JSON.stringify(resource)}); })()`); await sleep(300); };
  const pods = async () => { await openView('resource', 'pods'); await page.waitFor('#main tbody tr.clickable .row-menu', { timeout: 20000, visible: false }); await sleep(600); };
  // A box of the page in front: inside the window, and wide enough for what is in it.
  const inWindow = async (selector, what) => {
    const box = await page.eval(`(() => { const n = document.querySelector(${JSON.stringify(selector)}); if (!n) return null; const b = n.getBoundingClientRect(); return { ok: b.left >= 0 && b.top >= 0 && b.right <= innerWidth && b.bottom <= innerHeight, at: [b.left, b.top, b.right, b.bottom].map(Math.round).join(' '), sideways: n.scrollWidth - n.clientWidth }; })()`);
    if (!box) fail(`${what} did not open`); else if (!box.ok) fail(`${what} is not inside the window (${box.at})`); else if (box.sideways > 1) fail(`${what} is ${box.sideways} pixels wider than itself`);
  };

  for (const window of SIZES) {
    await resize(window);
    const narrow = window.width <= NARROW;

    await step('the top bar', async () => {
      for (const [selector, what] of [['#sidebar-toggle', 'the sidebar button'], ['#command-open', 'the command search'], ['#namespace', 'the namespace choice'], ['#refresh', 'Refresh'], ['#local-terminal', 'Shell'], ['#create-manifest', 'Create']]) await expectReach(selector, what);
      const words = await page.eval(`['#local-terminal', '#create-manifest'].map(s => { const n = document.querySelector(s); const b = n.querySelector('.action-label').getBoundingClientRect(); return [n.textContent.trim(), n.title, b.width]; })`);
      for (const [name, title, wide] of words) if (!name || !title.includes(name) || wide > 1) fail(`the icon of ${name || 'a button'} needs a name and a tooltip with it (${JSON.stringify([name, title, wide])})`);
    });

    await step('the sidebar', async () => {
      if (await folded() !== narrow) fail(narrow ? 'the sidebar is not folded' : 'the sidebar is folded');
      if (!narrow) return;
      const width = () => page.eval(`document.querySelector('#main').clientWidth`);
      const before = await width();
      await page.click('#sidebar-toggle');
      await expectReach('#context-switcher', 'the cluster button in the open sidebar'); await expectReach('#sidebar-toggle', 'the button that folds it again');
      if (await width() !== before) fail('the open sidebar squeezes the page');
      await page.press('Escape');
      if (!await folded()) fail('Escape does not fold the sidebar');
      await page.click('#sidebar-toggle'); await page.click('.rail-button[data-section="problems"]');
      if (!await folded()) fail('choosing an entry does not fold the sidebar');
      if (await page.eval(`document.querySelector('#breadcrumb').textContent`) !== 'Workspace/Problems') fail('the entry chosen in the sidebar was not opened');
      if (await stored('rubban.sidebarCollapsed') !== null) fail('a fold the window made was remembered');
    });

    await step('no page scrolls sideways', async () => {
      for (const [section, resource, ready] of [['overview', undefined, '.two-columns table tbody tr'], ['advisor', undefined, '.advisor-row, .advisor-group'], ['problems', undefined, '.problem-row'], ['settings', undefined, '.access-table tbody tr'], ['resource', 'events', '#main tbody tr'], ['resource', 'nodes', '#main tbody tr']]) {
        await openView(section, resource); await page.waitFor(ready, { timeout: 20000, visible: false }); await sleep(300);
        const wide = await page.eval(`(() => { const main = document.querySelector('#main'); return main.scrollWidth - main.clientWidth; })()`);
        if (wide > 0) fail(`${resource || section} is ${wide} pixels wider than the window has room for`);
        if (section === 'settings') { const cut = await page.eval(`(() => { const cell = document.querySelector('.access-table tbody td:last-child').getBoundingClientRect(); const box = document.querySelector('.access-scroll').getBoundingClientRect(); return Math.round(cell.right - box.right); })()`); if (cut > 0) fail(`the Result column of Access is ${cut} pixels off to the right`); }
      }
    });

    await step('a list and its row menu', async () => {
      await pods();
      const list = await page.eval(`(() => {
        const box = document.querySelector('#main .table-scroll').getBoundingClientRect(); const top = box.top + document.querySelector('#main thead').getBoundingClientRect().height; const bottom = Math.min(box.bottom, document.querySelector('#main').getBoundingClientRect().bottom);
        const rows = [...document.querySelectorAll('#main tbody tr.clickable')].filter(tr => { const b = tr.getBoundingClientRect(); return b.top >= top - 1 && b.bottom <= bottom + 1; });
        rows[0]?.querySelector('.row-menu').setAttribute('data-small', 'menu');
        return { rows: rows.length, menu: ${REACH}(rows[0]?.querySelector('.row-menu')) };
      })()`);
      if (list.rows < 5) fail(`${list.rows} rows of Pods are in view, not five`);
      if (list.menu) fail(`the ⋮ of a row is ${list.menu}`);
      await press('[data-small=menu]'); await inWindow('.popup-menu', 'the row menu'); await page.press('Escape');
      // The cells slide under the ⋮: whatever the row's colour, nothing may show through it.
      for (const theme of ['dark', 'light']) {
        await page.setTheme(theme);
        await page.hover('#main tbody tr.tone-bad td.name');
        const glass = await page.eval(`(() => {
          const opaque = cell => { const parts = getComputedStyle(cell).backgroundColor.match(/[\\d.]+/g).map(Number); return parts.length < 4 || parts[3] === 1; };
          const row = name => document.querySelector('#main tbody tr.clickable' + name); const chosen = row(':not(:hover)'); chosen.classList.add('selected-row');
          const rows = { 'the row under the mouse': row(':hover'), 'a selected row': chosen, 'a failing row': row('.tone-bad:not(:hover)'), 'a warning row': row('.tone-warn') };
          const seen = Object.entries(rows).filter(([, tr]) => !tr || !opaque(tr.querySelector('.menu-col'))).map(([name, tr]) => (tr ? name : name + ' (there is none)'));
          chosen.classList.remove('selected-row'); return seen;
        })()`);
        for (const name of glass) fail(`in the ${theme} theme the text under the ⋮ of ${name} shows through`);
      }
    });

    await step('the row menu of Rightsizing', async () => {
      await openView('rightsizing'); await page.waitFor('.rs-table tbody tr.rs-row .row-menu', { timeout: 20000, visible: false }); await sleep(300);
      const menu = await page.eval(`(() => { document.querySelector('.rs-table').scrollIntoView({ block: 'start' }); const head = document.querySelector('.rs-table thead').getBoundingClientRect().bottom; const row = [...document.querySelectorAll('.rs-table tbody tr.rs-row')].find(tr => tr.getBoundingClientRect().top >= head); return ${REACH}(row?.querySelector('.row-menu')); })()`);
      if (menu) fail(`the ⋮ of a workload is ${menu}`);
    });

    await step('the details, dialogs and the palette', async () => {
      await pods();
      await press('#main tbody tr.clickable td.name');
      await page.waitFor('#drawer .detail-tabs', { timeout: 15000 }); await inWindow('#drawer', 'the details'); await expectReach('#drawer-close', 'the × of the details');
      await page.press('Escape'); await sleep(200);
      for (const [open, selector, what] of [[() => press('#create-manifest'), '#action-dialog', 'the Create dialog'], [() => page.press('Control+k'), '#command-dialog', 'the command palette'], [() => page.press('Control+Shift+k'), '#switcher-dialog', 'the cluster switcher']]) {
        await open(); await page.waitFor(`${selector}[open]`); await sleep(400); await inWindow(selector, what); await page.eval(`document.querySelector('${selector}').close()`); await sleep(200);
      }
    });

    await step('the log dock', async () => {
      await pods();
      await page.eval(`(async () => { const { hooks } = await import('/kit.js'); hooks.openLogs({ context: 'fakeapi', namespace: 'ns-02', pod: 'app-2-7c66c444db-00002', containers: ['app-2'] }); })()`);
      await page.waitForFunction(`/INFO /.test(document.querySelector('#dock .log-output')?.textContent || '')`, { timeout: 20000 });
      const dock = await page.eval(`(() => {
        const dock = document.querySelector('#dock').getBoundingClientRect(); const main = document.querySelector('#main').getBoundingClientRect();
        const cut = [...document.querySelectorAll('#dock .dock-toolbar :is(button, select, input, label)')].filter(n => { const b = n.getBoundingClientRect(); return b.width && (b.right > dock.right + 0.5 || b.left < dock.left); }).map(n => n.textContent || n.placeholder);
        return { dock: dock.height, page: main.height, lines: Math.floor(document.querySelector('#dock .log-output').clientHeight / 19), cut };
      })()`);
      if (dock.dock > (dock.dock + dock.page) * 0.6 + 1) fail(`the dock takes ${dock.dock} of the ${dock.dock + dock.page} pixels it shares with the page`);
      if (dock.page < 179.5) fail(`the dock leaves the page ${dock.page} pixels`);
      if (dock.lines < 3) fail(`${dock.lines} lines of the log are in view`);
      if (dock.cut.length) fail(`controls of the log are off the edge: ${dock.cut.join(', ')}`);
      for (const [selector, what] of [['#dock-max', 'Maximize'], ['#dock-close', 'the × of the dock']]) await expectReach(selector, what);
      // Its upper edge pressed while it is maximized, the dock is back at the height it had.
      await page.click('#dock-max'); const edge = await page.eval(`(() => { const b = document.querySelector('#dock-resize').getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 }; })()`);
      await page.mouse(edge.x, edge.y); const height = await page.eval(`document.querySelector('#dock').getBoundingClientRect().height`);
      if (Math.abs(height - dock.dock) > 1) fail(`the edge of a maximized dock pressed, it is ${height} pixels high, not ${dock.dock}`);
      await page.click('#dock-close');
      if (await stored('rubban.dock.height') !== null) fail('a height the window made was remembered');
    });
  }

  await step('the tour', async () => {
    await page.eval(`(async () => { const { hooks } = await import('/kit.js'); hooks.takeTour(); })()`);
    const seen = [];
    for (let i = 0; i < 20 && await page.count('.tour-card'); i++) {
      await sleep(700); const title = await page.text('.tour-title'); seen.push(title);
      await inWindow('.tour-card', `the card "${title}"`);
      const hidden = await page.eval(`(() => { const spot = document.querySelector('.tour-spot'); if (spot.hidden) return ''; const b = spot.getBoundingClientRect(); const at = document.elementsFromPoint(b.left + b.width / 2, b.top + b.height / 2).filter(n => !n.closest('.tour-card, .tour-backdrop, .tour-spot'))[0]; return at && at !== document.documentElement && at !== document.body ? '' : 'nothing'; })()`);
      if (hidden) fail(`the card "${title}" points at ${hidden}`);
      const inside = ['Pick a cluster', 'The sidebar', 'Problems', 'Settings'].includes(title);
      if (await folded() === inside) fail(`the sidebar is ${inside ? 'folded' : 'open'} for "${title}"`);
      await press('.tour-buttons .primary');
    }
    if (seen.length < 9) fail(`the tour showed ${seen.length} cards: ${seen.join(', ')}`);
    if (!await folded()) fail('the tour leaves the sidebar open');
    const shifted = await page.eval(`document.querySelector('.topbar').getBoundingClientRect().left + document.querySelector('.workspace').scrollLeft`);
    if (shifted) fail(`the tour leaves the page ${shifted} pixels aside`);
  });

  await step('made wide again', async () => {
    await resize({ width: 1440, height: 900 });
    if (await folded()) fail('the sidebar stays folded');
    const labels = await page.eval(`['#local-terminal', '#create-manifest'].map(s => document.querySelector(s + ' .action-label').getBoundingClientRect().width)`);
    if (labels.some(width => width < 20)) fail('Shell and Create have no words');
  });
  return { failures, done };
}

export const scenarios = [{ name: 'small', launch: { width: 900, height: 600 }, run }];
