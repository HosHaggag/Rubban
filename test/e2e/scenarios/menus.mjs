// Right-click menus. One cluster: every object's menu opens at the pointer inside the window, names what
// it acts on, has nothing destructive first or beside the pointer, and gives the keyboard back. Two
// clusters: a menu belongs to the page it was opened on (when a key brings another tab, cluster or view
// to the front it closes, instead of staying open over a list it does not belong to: Restart in a menu
// opened on staging restarted staging's Deployment while the window showed production).
import { drive } from '../drive.mjs';

// What the open menu shows: its texts, its place, and which item is nearest to (x, y).
const LOOK = `(() => {
  const menu = document.querySelector('.popup-menu'); if (!menu) return null;
  const box = menu.getBoundingClientRect();
  const items = [...menu.querySelectorAll('.menu-item')];
  return { heads: [...menu.querySelectorAll('.menu-heading')].map(node => node.textContent), labels: items.map(node => node.lastChild.textContent), danger: items.map(node => node.classList.contains('danger')), disabled: items.map(node => Boolean(node.disabled)),
    tops: items.map(node => node.getBoundingClientRect().top), bottoms: items.map(node => node.getBoundingClientRect().bottom),
    left: box.left, top: box.top, right: box.right, bottom: box.bottom, width: innerWidth, height: innerHeight, focus: menu.contains(document.activeElement) };
})()`;

// Right-clicks an element and reads the menu; throws when it breaks a rule every menu keeps.
export function menus(page) {
  const ui = drive(page);
  const read = () => ui.until(() => page.eval(LOOK), Boolean, { timeout: 3000 });
  // at: { x, y } of the pointer, or null for a menu opened with the keyboard.
  async function rules(at) {
    const menu = await read();
    if (!menu) throw new Error('no menu opened');
    const said = menu.labels.join(', ');
    if (menu.left < 0 || menu.top < 0 || menu.right > menu.width || menu.bottom > menu.height) throw new Error(`the menu is outside the window: ${JSON.stringify(menu)}`);
    if (menu.danger[0]) throw new Error(`a destructive item is first: ${said}`);
    if (!menu.focus) throw new Error('the keyboard is not in the menu');
    if (at) {
      if (at.x >= menu.left && at.x <= menu.right && at.y >= menu.top && at.y <= menu.bottom) throw new Error(`the menu is under the pointer: ${said}`);
      const away = menu.tops.map((top, index) => Math.max(0, top - at.y, at.y - menu.bottoms[index]));
      const near = away.indexOf(Math.min(...away));
      if (menu.danger[near] && away[near] < 24) throw new Error(`"${menu.labels[near]}" is ${Math.round(away[near])} px from the pointer: ${said}`);
    }
    return menu;
  }
  // The point of the element to press: its middle.
  const middle = async (sel, text) => page.eval(`(() => { const node = document.querySelector(${JSON.stringify(await ui.find(sel, text))}); node.scrollIntoView({ block: 'nearest', inline: 'nearest' }); const box = node.getBoundingClientRect(); return { x: box.left + box.width / 2, y: box.top + box.height / 2 }; })()`);
  async function rightClick(sel, text) {
    const at = await middle(sel, text);
    await page.mouse(at.x, at.y, { button: 'right' });
    return rules(at);
  }
  const choose = label => ui.click('.popup-menu .menu-item', label instanceof RegExp ? label : new RegExp(`${label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`));
  const gone = async () => { const left = await ui.until(() => page.eval(LOOK), menu => !menu, { timeout: 1500 }); if (left) throw new Error(`the menu is still open: ${left.labels.join(', ')}`); };
  const expect = (menu, wanted, unwanted = []) => {
    const missing = wanted.filter(label => !menu.labels.includes(label)); const extra = unwanted.filter(label => menu.labels.includes(label));
    if (missing.length || extra.length) throw new Error(`${missing.length ? `missing ${missing.join(', ')}` : ''}${extra.length ? ` not expected: ${extra.join(', ')}` : ''} in: ${menu.labels.join(', ')}`);
  };
  return { ui, read, rules, middle, rightClick, choose, gone, expect };
}

async function helper(page) {
  const failures = []; const done = [];
  const { ui, read, rules, middle, rightClick, choose, gone, expect } = menus(page);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[menus] ${label}: ${error.message}`); } finally { await page.press('Escape'); await page.press('Escape'); } }
  const same = (now, wanted, what) => { if (now !== wanted) throw new Error(`${what}: "${now}", not "${wanted}"`); };
  const focus = () => page.eval(`(() => { const at = document.activeElement; const row = at.closest('tr[data-key]'); return row ? 'row ' + row.querySelector('td.name')?.textContent + (at.classList.contains('row-menu') ? ' menu' : '') : at.dataset.column ? 'column ' + at.dataset.column : at.id || at.tagName; })()`);
  // Whether the browser's own menu would show for a right-click here: nothing prevented the event.
  const native = async (at, options = {}) => {
    await page.eval(`(() => { window.__native = null; addEventListener('contextmenu', event => { window.__native = !event.defaultPrevented; }, { once: true }); })()`);
    await page.mouse(at.x, at.y, { button: 'right', ...options });
    return ui.until(() => page.eval('window.__native'), value => value !== null, { timeout: 2000 });
  };

  await ui.openView('Config Maps'); await page.waitFor('#main tbody td.name');
  const name = await page.eval(`document.querySelector('#main tbody tr[data-key] td.name').textContent`);
  await check('a row: at the pointer, and Escape gives the row the keyboard back', async () => {
    await rightClick('#main tbody td.name', name);
    await page.press('Escape'); await gone(); same(await focus(), `row ${name}`, 'the keyboard is on');
  });
  await check('the Menu key opens it at the focused row', async () => {
    await page.press('ContextMenu'); await rules(null); await page.press('Escape'); await gone(); same(await focus(), `row ${name}`, 'the keyboard is on');
  });
  await check('a right-click on the open menu leaves it as it is', async () => {
    const menu = await rightClick('#main tbody td.name', name);
    await page.mouse(menu.left + 30, menu.top + 40, { button: 'right' });
    same((await read())?.labels.join(), menu.labels.join(), 'the menu');
  });
  await check('scrolling the list closes the menu', async () => {
    await rightClick('#main tbody td.name', name);
    await page.eval(`(() => { const box = document.querySelector('#main .table-scroll'); box.style.maxHeight = '120px'; box.scrollTop = 40; })()`);
    await gone(); await page.eval(`(() => { const box = document.querySelector('#main .table-scroll'); box.scrollTop = 0; box.style.maxHeight = ''; })()`);
  });
  await check('scrolling something else leaves it open', async () => {
    await rightClick('#main tbody td.name', name);
    await page.eval(`(() => { const box = document.createElement('div'); box.id = 'scrolls'; box.style.cssText = 'position:fixed;top:0;left:0;width:50px;height:50px;overflow:auto'; box.innerHTML = '<div style="height:500px"></div>'; document.body.append(box); box.scrollTop = 100; })()`);
    await new Promise(resolve => setTimeout(resolve, 300)); const open = await read(); await page.eval(`document.querySelector('#scrolls').remove()`); if (!open) throw new Error('it closed');
  });
  await check('a column head sorts and hides its column', async () => {
    expect(await rightClick('#main thead th', /^Age/), ['Sort ascending', 'Sort descending', 'Hide this column', 'Columns…'], ['Reset width']);
    await choose('Sort descending');
    await ui.until(() => page.eval(`document.querySelector('#main th[data-column=age]').getAttribute('aria-sort')`), value => value === 'descending', { timeout: 1000 });
    same(await page.eval(`document.querySelector('#main th[data-column=age]').getAttribute('aria-sort')`), 'descending', 'Age is sorted'); same(await focus(), 'column age', 'the keyboard is on');
    await rightClick('#main thead th', /^Age/); await choose('Hide this column'); await ui.until(() => page.count('#main th[data-column=age]'), count => !count, { timeout: 1000 });
    same(await page.count('#main th[data-column=age]'), 0, 'columns named Age');
    await rightClick('#main thead th', 'Name'); await choose('Columns…'); same((await read()).heads.join(), 'Columns', 'the menu'); await ui.click('.popup-menu .menu-item', 'Age'); await page.press('Escape');
    same(await page.count('#main th[data-column=age]'), 1, 'columns named Age');
  });
  await check('the name column cannot be hidden', async () => expect(await rightClick('#main thead th', 'Name'), ['Sort ascending'], ['Hide this column']));
  await check('beside the rows: Refresh, Clear filter, Columns…', async () => {
    expect(await rightClick('#main .table-count', /item/), ['Refresh', 'Columns…'], ['Clear filter']); await page.press('Escape');
    await page.type('#main input.table-search', name); await rightClick('#main .table-count', /item/); await choose('Clear filter');
    same(await page.eval(`document.querySelector('#main input.table-search').value`), '', 'the filter');
  });
  await check('the browser\'s own menu stays in a text field, with Shift and on selected text, and nowhere else', async () => {
    const field = await page.center('#main input.table-search'); same(await native(field), true, 'in a text field'); await page.press('Escape');
    const cell = await middle('#main tbody td.name', name); same(await native(cell, { modifiers: 8 }), true, 'with Shift'); if (await page.eval(LOOK)) throw new Error('Rubban\'s menu opened with Shift');
    const title = await page.center('#main h1'); same(await native(title), false, 'on the page title');
    const text = await page.eval(`(() => { const p = document.querySelector('#main .page-heading p'); getSelection().selectAllChildren(p); const box = p.getClientRects()[0]; return { x: box.left + 20, y: box.top + box.height / 2 }; })()`);
    same(await native(text), true, 'on selected text'); await page.eval('getSelection().removeAllRanges()');
    same(await native(text), false, 'on the same text, not selected');
  });
  return { failures, done };
}

// The keyboard keeps its place: after a sidebar entry, a tab or a dock tab is pressed, after a chosen menu
// item and its dialog, and around the details of an application and a Helm release.
async function place(page) {
  const failures = []; const done = [];
  const { ui, choose } = menus(page);
  const focus = () => page.eval(`(() => { const at = document.activeElement; const row = at.closest('tr[data-key], .advisor-row'); return [at.closest('#navigation, #tabbar, #dock-tabs, #drawer, #main, #action-dialog')?.id || at.tagName, row ? (at === row ? 'row ' : at.classList.contains('row-menu') ? 'menu of ' : 'in ') + (row.querySelector('td.name')?.textContent || row.dataset.key) : at.getAttribute('aria-label') || at.textContent.trim().slice(0, 40)].join(': '); })()`);
  async function check(label, act, wanted) {
    try { await act(); const now = await ui.until(focus, value => value === wanted, { timeout: 2500 }); if (now !== wanted) throw new Error(`the keyboard is on "${now}", not "${wanted}"`); done.push(label); } catch (error) { failures.push(`[menus] ${label}: ${error.message}`); await page.press('Escape'); }
  }
  const on = async (sel, text) => page.eval(`document.querySelector(${JSON.stringify(await ui.find(sel, text))}).focus()`);
  const enter = (sel, text) => async () => { await on(sel, text); await page.press('Enter'); };
  const first = () => page.eval(`document.querySelector('#main tbody tr[data-key] td.name').textContent`);
  const row = (name, sel = '') => page.eval(`[...document.querySelectorAll('#main tr[data-key]')].find(tr => tr.querySelector('td.name').textContent === ${JSON.stringify(name)})${sel ? `.querySelector('${sel}')` : ''}.focus()`);

  await check('a sidebar group', enter('#navigation .nav-group', 'Config'), 'navigation: Config');
  await check('a sidebar entry', enter('#navigation .nav-item', 'Config Maps'), 'navigation: Config Maps');
  await check('a tab', async () => { await page.eval(`document.querySelector('#tabbar .tab').focus()`); await page.press('Enter'); await page.waitForFunction(`document.querySelector('#main h1')?.textContent === 'Cluster overview'`); }, `tabbar: ${await page.eval(`document.querySelector('#tabbar .tab').textContent.trim().slice(0, 40)`)}`);

  await ui.openView('Service Accounts'); await page.waitFor('#main tbody td.name');
  let name = await first();
  await check('a dialog opened from a row\'s ⋮', async () => { await row(name, '.row-menu'); await page.press('Enter'); await page.waitFor('.popup-menu'); await choose('Kubeconfig'); await page.waitFor('#action-dialog[open]'); await page.press('Escape'); }, `main: menu of ${name}`);
  await check('details opened from a row\'s menu', async () => { await row(name); await page.press('ContextMenu'); await page.waitFor('.popup-menu'); await choose('Edit'); await ui.drawerShows(name); await page.press('Escape'); }, `main: row ${name}`);
  await ui.openView('Pods'); await page.waitFor('#main tbody td.name'); name = await first();
  await check('an item that opens nothing on the page', async () => { await row(name); await page.press('ContextMenu'); await page.waitFor('.popup-menu'); await choose('Logs'); await page.waitFor('#dock-tabs .dock-tab'); }, `main: row ${name}`);
  await check('a dock tab', async () => { await page.focus('#dock-tabs .dock-tab'); await page.press('Enter'); }, `dock-tabs: ${await page.eval(`document.querySelector('#dock-tabs .dock-tab').textContent.trim().slice(0, 40)`)}`);
  await page.click('#dock-close');
  for (const view of ['Applications', 'Releases']) {
    await ui.openView(view); await page.waitFor('#main tbody td.name'); name = await first();
    await check(`${view}: Enter moves it into the details`, async () => { await row(name); await page.press('Enter'); }, `drawer: ${name}`);
    await check(`${view}: Escape gives it back to the row`, () => page.press('Escape'), `main: row ${name}`);
  }
  await ui.openView('Advisor'); await page.waitFor('#main .advisor-chips .chip-button');
  await check('a filter chip of Advisor', async () => { await page.focus('#main .advisor-chips .chip-button'); await page.press('Enter'); }, `main: ${await page.eval(`document.querySelector('#main .advisor-chips .chip-button').textContent`)}`);
  await ui.openView('Capacity'); await page.waitFor('#main .cap-node input[type=checkbox]');
  const pick = await page.eval(`document.querySelector('#main .cap-node input[type=checkbox]').getAttribute('aria-label')`);
  await check('a node picked in Capacity', async () => { await page.focus('#main .cap-node input[type=checkbox]'); await page.press('Space'); }, `main: ${pick}`);
  await ui.openView('Clusters'); await page.waitFor('#main .cluster-table input[type=checkbox]');
  await check('the pin of Clusters', async () => { await page.focus('#main .cluster-table input[type=checkbox]'); await page.press('Space'); }, `main: Pin fakeapi`);
  await page.press('Space');
  return { failures, done };
}

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  const front = () => page.eval(`document.querySelector('#context-switcher .context-name')?.textContent + ' / ' + document.querySelector('#main h1')?.textContent`);
  const menus = () => page.eval(`[...document.querySelectorAll('.popup-menu')].map(menu => menu.innerText.replace(/\\s+/g, ' ').trim()).join(' | ')`);
  const tab = async (title, cluster) => { await ui.click('#tabbar .tab', new RegExp(`${cluster}.*${title}|${title}.*${cluster}`)); await inFront(`${cluster} / ${title}`); };
  async function inFront(wanted) { const now = await ui.until(front, value => value === wanted); if (now !== wanted) throw new Error(`"${now}" is in front, not "${wanted}"`); }
  // Opens a menu, presses `keys`, and expects `wanted` in front and the menu gone.
  async function check(label, { from, open, keys, wanted }) {
    try {
      await tab(...from); await open(); await page.waitFor('.popup-menu');
      await page.press(keys); await inFront(wanted);
      const left = await ui.until(menus, text => !text, { timeout: 1500 });
      if (left) throw new Error(`the menu is still open over "${wanted}": ${left}`);
      done.push(label);
    } catch (error) { failures.push(`[menus] ${label}: ${error.message}`); await page.press('Escape'); }
  }
  const rowMenu = async () => { await page.type('#main input.table-search', 'app-1', { clear: true }); await ui.click('#main tbody td.name', 'app-1', { button: 'right' }); };
  const columnsMenu = () => page.click('#main .column-chooser');

  // Four tabs: Overview and Deployments on staging, then the same on prod.
  await ui.click('.context-choice strong', 'staging'); await inFront('staging / Cluster overview'); await ui.openView('Deployments');
  await page.press('Control+t'); await ui.click('#switcher-list .switcher-main strong', 'prod'); await inFront('prod / Cluster overview'); await ui.openView('Deployments');

  await check('a row menu, another view of the cluster', { from: ['Deployments', 'prod'], open: rowMenu, keys: 'Control+1', wanted: 'prod / Cluster overview' });
  await check('a row menu, the next tab on the other cluster', { from: ['Deployments', 'staging'], open: rowMenu, keys: 'Control+Tab', wanted: 'prod / Cluster overview' });
  await check('the Columns menu, its tab closed', { from: ['Deployments', 'staging'], open: columnsMenu, keys: 'Control+w', wanted: 'prod / Cluster overview' });
  return { failures, done };
}

export const scenarios = [{ name: 'menus', run: helper }, { name: 'menus', run: place }, { name: 'menus', clusters: 2, run }];
