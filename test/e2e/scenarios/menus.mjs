// Right-click menus. One cluster: every object's menu opens at the pointer inside the window, names what
// it acts on, has nothing destructive first or beside the pointer, and gives the keyboard back. Two
// clusters: a menu belongs to the page it was opened on (when a key brings another tab, cluster or view
// to the front it closes, instead of staying open over a list it does not belong to: Restart in a menu
// opened on staging restarted staging's Deployment while the window showed production).
import { sleep } from '../cdp.mjs';
import { drive, cluster } from '../drive.mjs';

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
      // Items a low window hides (the menu scrolls) are not beside anything.
      const away = menu.tops.map((top, index) => (menu.bottoms[index] <= menu.top || top >= menu.bottom ? Infinity : Math.max(0, top - at.y, at.y - Math.min(menu.bottoms[index], menu.bottom))));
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
    await page.eval(`document.querySelector('#main .page-heading').append(Object.assign(document.createElement('div'), { className: 'xterm', id: 'terminal', textContent: 'a terminal' }))`);
    same(await native(await page.center('#terminal')), true, 'in a terminal'); await page.eval(`document.querySelector('#terminal').remove()`);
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
  await check('a dialog whose row was replaced meanwhile', async () => { await row(name); await page.press('ContextMenu'); await page.waitFor('.popup-menu'); await choose('Kubeconfig'); await page.waitFor('#action-dialog[open]'); await page.eval(`(() => { const old = document.querySelector('#main tbody tr[data-key]'); window.__row = old; old.replaceWith(old.cloneNode(true)); })()`); await page.press('Escape'); }, `main: row ${name}`);
  await page.eval(`document.querySelector('#main tbody tr[data-key]').replaceWith(window.__row)`);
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
  // Unpinned again, and saved, before the next browser starts.
  await page.waitFor('#context-favorites [data-name]'); await page.press('Space'); await page.waitForFunction(`!document.querySelector('#context-favorites [data-name]')`);
  return { failures, done };
}

// Every kind of object that has a menu: what the menu says it is, some of its items, and what the items do.
async function objects(page, { apiUrl }) {
  const failures = []; const done = [];
  const { ui, read, rightClick, choose, gone, expect } = menus(page);
  const api = cluster(apiUrl); let shown = '';
  const open = async view => { if (view && view !== shown) { if (view.startsWith('#')) await page.click(view); else await ui.openView(view); shown = view; } };
  // object: { view, sel, text } to right-click, head what the menu calls it, has and hasNot its labels.
  async function check(label, { view, sel = '#main tbody tr[data-key] td.name', text, head, has = [], hasNot = [], then }) {
    try {
      await open(view); const menu = await rightClick(sel, text);
      if (head && menu.heads[0] !== head) throw new Error(`the menu is of "${menu.heads[0]}", not "${head}"`);
      expect(menu, has, hasNot);
      if (then) await then(menu); else { await page.press('Escape'); await gone(); }
      done.push(label);
    } catch (error) { failures.push(`[menus] ${label}: ${error.message}`); await page.press('Escape'); await page.press('Escape'); }
  }
  const is = async (js, wanted, what) => { const now = await ui.until(() => page.eval(js), value => value === wanted); if (now !== wanted) throw new Error(`${what} is ${JSON.stringify(now)}, not ${JSON.stringify(wanted)}`); };
  const heading = wanted => is(`document.querySelector('#main h1')?.textContent`, wanted, 'the page');
  const namespace = wanted => is(`document.querySelector('#namespace').value`, wanted, 'the namespace');
  const all = () => page.eval(`(() => { const select = document.querySelector('#namespace'); select.value = '*'; select.dispatchEvent(new Event('change')); })()`);
  // What is copied, without asking the machine's clipboard.
  await page.eval(`(() => { const clip = navigator.clipboard; clip.writeText = async text => { window.__copied = text; }; clip.write = async ([item]) => { window.__copied = await (await item.getType('text/plain')).text(); }; })()`);
  const copied = (test, what) => ui.until(() => page.eval('window.__copied'), text => test.test(text || '')).then(text => { if (!test.test(text || '')) throw new Error(`${what}: copied ${JSON.stringify(text)?.slice(0, 200)}`); });

  const COMMON = ['Open details', 'Copy name', 'Copy namespace/name', 'Copy as kubectl', 'Copy YAML', 'Show only this namespace', 'Compare…', 'Edit', 'Delete'];
  await open('Pods'); await page.waitFor('#main tbody td.name'); await page.type('#main input.table-search', 'checkout-7c9d4f6b8-m8z3k');
  const pod = 'checkout-7c9d4f6b8-m8z3k';
  await check('a pod', { text: pod, head: `Pod ${pod}`, has: [...COMMON, 'Logs', 'Shell', 'Attach', 'Evict', 'Previous logs', 'Open node', 'Open owner', 'Snapshot', 'Timeline of this object'] });
  await check('a pod, with the pointer on its Namespace cell', { sel: '#main tbody tr[data-key] a.link', text: 'incidents', head: `Pod ${pod}`, has: [...COMMON, 'Evict'], then: async menu => {
    if (menu.heads[1] !== 'Namespace incidents') throw new Error(`the linked object is "${menu.heads[1]}"`);
    if (menu.labels.slice(-3).join() !== 'Open,Copy name,Show only this namespace') throw new Error(`it ends with ${menu.labels.slice(-3)}`);
    await choose('Copy as kubectl'); await copied(new RegExp(`^kubectl get pods ${pod} -n incidents --context=fakeapi -o yaml$`), 'Copy as kubectl');
  } });
  await check('Copy YAML', { text: pod, then: async () => { await choose('Copy YAML'); await copied(/kind: Pod/, 'Copy YAML'); } });
  await check('Show only this namespace', { text: pod, then: async () => { await choose('Show only this namespace'); await namespace('incidents'); await heading('Pods'); await all(); } });
  await check('Open owner', { view: 'Pods', text: pod, then: async () => { await choose('Open owner'); await ui.until(() => page.text('#drawer-name'), name => name === 'checkout-7c9d4f6b8'); if (await page.text('#drawer-name') !== 'checkout-7c9d4f6b8') throw new Error('its ReplicaSet did not open'); await page.press('Escape'); } });
  await check('Timeline of this object', { text: pod, then: async () => { await choose('Timeline of this object'); await heading('Timeline'); await is(`document.querySelector('#main .tl-search').value`, pod, 'the filter'); shown = 'Timeline'; } });
  await check('a Timeline entry', { view: 'Timeline', sel: '#main .tl-entry .tl-title', text: /./, has: ['Open object', 'Copy title', 'Show only this object'] });
  await check('a Secret has neither Copy YAML nor Compare…', { view: 'Secrets', text: /./, has: ['Copy as kubectl', 'Edit', 'Delete'], hasNot: ['Copy YAML', 'Compare…'] });
  await check('a Deployment: Roll back… opens its revisions', { view: 'Deployments', text: 'checkout', head: 'Deployment checkout', has: [...COMMON, 'Scale', 'Restart', 'Map', 'Roll back…'], then: async () => { await choose('Roll back…'); await is(`[...document.querySelectorAll('#drawer details.detail-section')].find(node => node.querySelector('summary').textContent.startsWith('Revisions'))?.open`, true, 'Revisions'); await page.press('Escape'); } });
  await check('an annotation', { view: 'Deployments', text: 'checkout', then: async () => {
    await choose('Open details'); await ui.drawerShows('checkout'); await page.eval(`document.querySelectorAll('#drawer details').forEach(node => { node.open = true; })`);
    expect(await rightClick('#drawer .annotation-value', /./), ['Copy value']); await choose('Copy value'); await copied(new RegExp(`^${await page.text('#drawer .annotation-value')}`), 'Copy value'); await page.press('Escape');
  } });
  await check('Restart, and its card', { text: 'limitrange-refused', then: async () => { await choose('Restart'); expect(await rightClick('.rollout-card .rollout-title', 'limitrange-refused'), ['Logs', 'Details', 'Copy name', 'Stop watching'], ['limitrange-refused']); await choose('Stop watching'); await is(`document.querySelectorAll('.rollout-card').length`, 0, 'the number of cards'); } });
  await check('its Map', { text: 'checkout', then: async () => { await choose('Map'); await is(`document.querySelector('#drawer .detail-tabs .active')?.textContent`, 'Map', 'the tab in its details'); await page.waitFor('#drawer .topo-node'); } });
  await check('a node of the map', { sel: '#drawer .topo-node .topo-name', text: /./, has: ['Open details', 'Copy name', 'Delete'], then: () => page.press('Escape') });
  await page.press('Escape');
  await check('a volume claim', { view: 'Persistent Volume Claims', text: 'data-nearly-full', has: ['Expand…'] });
  await check('a node: Show in Capacity', { view: 'Nodes', text: 'node-02', head: 'Node node-02', has: ['Cordon', 'Drain', 'Copy name'], hasNot: ['Show only this namespace', 'Copy namespace/name'], then: async () => { await choose('Show in Capacity'); await heading('Capacity'); await is(`document.activeElement.textContent`, 'node-02', 'the keyboard'); shown = 'Capacity'; } });
  await check('a tile of Capacity', { view: 'Capacity', sel: '#main .cap-tile', text: /./, has: ['Open details', 'Logs', 'Evict', 'Delete'] });
  await check('a waiting pod', { sel: '#main .cap-wait strong', text: 'unschedulable', head: 'Pod unschedulable', has: ['Evict'] });
  await check('a node of Capacity', { sel: '#main .cap-node-name', text: 'node-00', head: 'Node node-00', has: ['Cordon'] });
  await check('a Namespace: its Topology', { view: 'Namespaces', text: 'incidents', has: ['Show only this namespace', 'Snapshot'], then: async () => { await choose('Topology of this namespace'); await heading('Topology'); await namespace('incidents'); await page.waitFor('#main .topo-node'); shown = 'Topology'; } });
  await check('a node of Topology', { sel: '#main .topo-node[data-id^="Deployment/"] .topo-name', text: /./, has: ['Scale', 'Restart', 'Map', 'Delete'] });
  // In a namespace where nothing else happens, so that no other change draws the map again.
  await check('a node of Topology, its Deployment paused since it was drawn', { view: 'Namespaces', text: 'cert-manager', then: async () => {
    await choose('Topology of this namespace'); shown = 'Topology'; await namespace('cert-manager');
    const node = `[...document.querySelectorAll('#main .topo-node')].find(node => node.dataset.id === 'Deployment/cert-manager/cert-manager')`;
    await page.waitForFunction(node); await sleep(1500);
    // The Menu key on the focused node, which the map brings into view.
    const menu = async () => { await page.eval(`${node}.focus()`); await page.press('ContextMenu'); return read(); };
    const path = '/apis/apps/v1/namespaces/cert-manager/deployments/cert-manager';
    expect(await menu(), ['Pause rollout']); await page.press('Escape'); await api.patch(path, { spec: { paused: true } }); await sleep(2500);
    try { expect(await menu(), ['Resume rollout'], ['Pause rollout']); } finally { await api.patch(path, { spec: { paused: null } }); }
    await page.press('Escape');
  } });
  await all();
  await check('a namespace card', { view: 'Topology', sel: '#main .topo-ns-name span', text: 'incidents', head: 'Namespace incidents', has: ['Map it', 'Show only this namespace', 'Open namespace details'] });
  await check('an event', { view: 'Events', sel: '#main tbody tr[data-key] td', text: /./, has: ['Open the involved object', 'Copy message'], then: async () => { await choose("Show only this object's events"); await is(`/^\\w+ \\S+$/.test(document.querySelector('#main input.table-search').value)`, true, 'a filter of a kind and a name'); } });
  await check('a Problems row', { view: '#problems-button', sel: `#main .problem-row strong`, text: pod, head: `Pod ${pod}`, has: ['Open details', 'Logs', 'What changed?', 'Snapshot', 'Snooze 1 h', 'Copy name', 'Show only this cluster', 'Evict'] });
  await check('a Fleet cell', { view: 'Fleet', sel: '#main .fleet-cell .fleet-tags', text: /./, has: ['Open in fakeapi', 'Open in a new tab', 'Compare with…', 'Copy image tags'] });
  await check('a Fleet column', { sel: '#main .fleet-col-head', text: 'fakeapi', head: 'Cluster fakeapi', has: ['Open cluster in a new tab', 'Remove from the matrix'] });
  await check('a Helm release', { view: 'Releases', text: /./, has: ['Details', 'Upgrade', 'Rollback', 'Copy name', 'Uninstall'] });
  await check('a workload in Rightsizing', { view: 'Rightsizing', sel: '#main .rs-row .rs-workload', text: /./, has: ['Apply…', 'Open workload', 'Copy name'] });
  await check('an Advisor finding', { view: 'Advisor', sel: '#main .advisor-row .problem-kind', text: /./, has: ['Suppress', 'Open object', 'Copy name'] });
  await check('an Argo CD application', { view: 'Argo CD · Manage', text: /./, has: ['Open details', 'Sync…', 'Copy name', 'Edit', 'Delete', 'Delete without cascade'] });
  await check('an Argo CD error: Sync… opens with what the application declares now', { view: 'Argo CD · Manage', sel: '#main .table-panel:last-child td.name', text: 'billing', then: async () => {
    await page.press('Escape'); await api.patch('/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/billing', { spec: { syncPolicy: { syncOptions: ['ServerSideApply=true'], retry: { limit: 7 } } } }); await sleep(2500);
    await rightClick('#main .table-panel:last-child td.name', 'billing'); await choose('Sync…'); await page.waitFor('#action-dialog[open] [name=serverSideApply]');
    await is(`(() => { const form = document.querySelector('#action-dialog form'); return [form.serverSideApply.checked, form.retry.checked, form.retryLimit.value].join(); })()`, 'true,true,7', 'what the dialog opens with'); await page.press('Escape');
  } });
  await check('an application', { view: 'Applications', text: /./, has: ['Open details', 'Copy name', 'Show only this namespace'] });

  // The details of the pod: its header, a label, a container, a link.
  try { await ui.openDetails('Pods', pod); shown = 'Pods'; await page.eval(`document.querySelectorAll('#drawer details').forEach(node => { node.open = true; })`); } catch (error) { failures.push(`[menus] the details: ${error.message}`); }
  await check('the header of the details', { sel: '#drawer-name', text: pod, head: `Pod ${pod}`, has: ['Copy kind/name', 'Logs', 'Delete'], hasNot: ['Open details'] });
  await check('a container', { sel: '#drawer .container-card strong', text: /./, has: ['Logs', 'Previous logs', 'Shell', 'Copy image', 'Copy container name'] });
  await check('an owner', { sel: '#drawer a.link', text: 'checkout-7c9d4f6b8', head: 'ReplicaSet checkout-7c9d4f6b8', has: ['Open', 'Copy name'] });
  await check('a label: Filter the list by this label', { sel: '#drawer .chip', text: /^app=/, has: ['Copy key=value', 'Copy value'], then: async () => { await choose('Filter the list by this label'); await is(`document.querySelector('#main input.table-search').value.startsWith('app=')`, true, 'the filter of the list'); } });
  await page.press('Escape');

  // The window around the page.
  await check('a sidebar entry: Open in a new tab', { sel: '#navigation .nav-label', text: 'Nodes', has: ['Open'], then: async () => { const before = await page.count('#tabbar .tab'); await choose('Open in a new tab'); await heading('Nodes'); await is(`document.querySelectorAll('#tabbar .tab').length`, before + 1, 'the number of tabs'); shown = 'Nodes'; } });
  await check('a sidebar entry of an add-on', { sel: '#navigation [data-addon] .nav-label', text: /./, has: ['Remove from the sidebar'] });
  await check('a sidebar group: Collapse all', { sel: '#navigation .nav-group .nav-label', text: 'Config', has: ['Expand all'], then: async () => { await choose('Collapse all'); await is(`document.querySelectorAll('#navigation .nav-children').length`, 0, 'the number of open groups'); } });
  await check('a certificate has the action of its add-on', { view: 'cert-manager Certificates', text: /./, has: ['Renew now', 'Copy as kubectl', 'Edit', 'Delete'] });
  await check('a rail button', { sel: '.rail-button[data-section="ai"]', text: /^$/, has: ['Open in a new tab'] });
  await check('the sidebar\'s cluster', { sel: '#context-switcher .context-name', text: 'fakeapi', head: 'Cluster fakeapi', has: ['Open in a new tab', 'Pin', 'Check my access', 'Manage clusters…', 'Copy context name', 'Reload kubeconfig'] });
  await check('the status bar\'s cluster', { sel: '#workspace-context', text: 'fakeapi', head: 'Cluster fakeapi' });
  try {
    await page.press('Control+Shift+K'); await page.waitFor('#switcher-list .switcher-row');
    await rightClick('#switcher-list .switcher-text strong', 'fakeapi'); await page.press('Escape'); await gone();
    if (!await page.eval(`document.querySelector('#switcher-dialog').open`)) throw new Error('Escape closed the switcher with the menu');
    await rightClick('#switcher-list .switcher-text strong', 'fakeapi'); await choose('Pin'); await is(`document.querySelectorAll('#context-favorites [data-name="fakeapi"]').length`, 1, 'the number of pins');
    await page.press('Escape'); done.push('a row of the switcher, inside its dialog');
  } catch (error) { failures.push(`[menus] a row of the switcher: ${error.message}`); await page.press('Escape'); }
  await check('a pinned cluster', { sel: '#context-favorites [data-name="fakeapi"]', text: /^$/, head: 'Cluster fakeapi', then: async () => { await choose('Unpin'); await is(`document.querySelectorAll('#context-favorites [data-name="fakeapi"]').length`, 0, 'the number of pins'); } });
  await check('a row of the Clusters page', { view: 'Clusters', sel: '#main .cluster-table small', text: 'fakeapi', head: 'Cluster fakeapi', has: ['Check my access'] });
  await check('a session in the dock', { view: 'Pods', text: /./, then: async () => { await choose('Logs'); await page.waitFor('#dock-tabs .dock-tab'); expect(await rightClick('#dock-tabs .dock-tab-title', /./), ['Copy title', 'Copy as kubectl', 'Close', 'Close others', 'Close all']); await choose('Close all'); await is(`document.querySelectorAll('#dock-tabs .dock-tab').length`, 0, 'the number of sessions'); } });
  await check('a tab: Close others', { sel: '#tabbar .tab-title', text: 'Overview', has: ['Refresh', 'New tab on this cluster', 'Switch cluster…', 'Copy cluster name', 'Close', 'Close tabs to the right', "Close this cluster's tabs"], hasNot: ['Sign in again'], then: async () => { await choose('Close others'); await heading('Cluster overview'); await is(`document.querySelectorAll('#tabbar .tab').length`, 1, 'the number of tabs'); shown = ''; } });

  await check('a port forward', { view: 'Pods', text: 'billing-mq-server-0', then: async () => {
    await choose('Port forward'); await page.waitFor('#action-dialog[open] select[name="open"]'); await page.eval(`document.querySelector('#action-dialog select[name="open"]').value = ''`);
    await page.click('#action-dialog button[type="submit"]'); await ui.until(() => page.text('#action-dialog .form-status'), text => text && text !== 'Working…', { timeout: 15000 }); await page.press('Escape');
    await open('Port Forwarding'); const menu = await rightClick('#main tbody tr[data-key] td.name', 'billing-mq-server-0');
    expect(menu, ['Open in browser', 'Open the Pod', 'Restart', 'Copy address', 'Copy local port', 'Stop']); await choose('Open the Pod'); await ui.drawerShows('billing-mq-server-0'); await page.press('Escape');
    await rightClick('#main tbody tr[data-key] td.name', 'billing-mq-server-0'); await choose('Stop'); await is(`[...document.querySelectorAll('#main tbody tr[data-key] td.name')].filter(cell => cell.textContent === 'billing-mq-server-0').length`, 0, 'the number of its forwards');
  } });
  // A destructive item does what its button does.
  await open('Pods'); await page.waitFor('#main input.table-search'); await page.type('#main input.table-search', 'app-1-');
  await check('Evict', { text: /^app-1-/, then: async menu => {
    const name = menu.heads[0].replace('Pod ', ''); const after = (await (await fetch(`${apiUrl}/_fakeapi/requests?after=999999999`)).json()).next;
    await choose('Evict'); const sent = await ui.until(async () => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=${after}`)).json()).items.filter(item => item.method === 'POST' && item.path.includes(`${name}/eviction`)).length, count => count > 0);
    if (sent !== 1) throw new Error(`${sent} evictions of ${name} reached the cluster`);
  } });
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

// With staging in front, a menu opened on something of prod acts on prod: each cluster's own request log
// shows what about the object arrived where, and that staging was sent no change.
async function across(page, { apiUrls }) {
  const failures = []; const done = [];
  const { ui, rightClick, choose, gone } = menus(page);
  const log = async (cluster, after) => (await (await fetch(`${apiUrls[cluster]}/_fakeapi/requests?after=${after}`)).json());
  const env = () => page.eval(`document.documentElement.dataset.env || ''`);
  const front = async wanted => { const now = await ui.until(env, value => value === wanted); if (now !== wanted) throw new Error(`${now || 'no cluster'} is in front, not ${wanted}`); };
  const tabs = () => page.eval(`[...document.querySelectorAll('#tabbar .tab .tab-ctx')].map(node => node.textContent.trim())`);
  const staging = async () => { if (await env() !== 'staging') await ui.click('#tabbar .tab', /staging/); await front('staging'); };
  const writes = items => items.filter(item => !['GET', 'HEAD'].includes(item.method)).map(item => `${item.method} ${item.path.split('?')[0]}`);
  // act() is done with staging in front. name: what the requests about the object hold; wrote: the change
  // that has to reach prod, none when it is left out; ends: which cluster is in front afterwards.
  async function check(label, { go, act, name, wrote, ends }) {
    try {
      await staging(); await go(); await staging();
      const marks = {}; for (const cluster of Object.keys(apiUrls)) marks[cluster] = (await log(cluster, 999999999)).next;
      const open = await tabs();
      await act();
      const arrived = async () => (await log('prod', marks.prod)).items.filter(item => item.path.includes(name) && (!wrote || wrote.test(`${item.method} ${item.path}`)));
      if (name && !(await ui.until(arrived, items => items.length)).length) throw new Error(`nothing about ${name}${wrote ? ` that changes it (${wrote})` : ''} reached prod: ${(await log('prod', marks.prod)).items.slice(0, 8).map(item => `${item.method} ${item.path}`).join(', ')}`);
      if (ends) await front(ends);
      const other = (await log('staging', marks.staging)).items; const about = name ? other.filter(item => item.path.includes(name)) : [];
      if (writes(other).length) throw new Error(`staging was sent ${writes(other).join(', ')}`);
      if (about.length) throw new Error(`staging was asked about it: ${about.map(item => item.path).slice(0, 3).join(', ')}`);
      if (!wrote && writes((await log('prod', marks.prod)).items).filter(path => !path.includes('selfsubject')).length) throw new Error(`prod was changed: ${writes((await log('prod', marks.prod)).items).join(', ')}`);
      if (!(await tabs()).some(title => title === 'staging') || (await tabs()).length < open.length) throw new Error(`the tab of staging is gone: ${await tabs()}`);
      done.push(label);
    } catch (error) { failures.push(`[menus] ${label}: ${error.message}`); }
    await page.eval(`document.querySelectorAll('dialog[open]').forEach(node => node.close())`); await page.press('Escape'); await page.press('Escape');
  }
  const says = async (menu, cluster) => { const head = await page.text('.popup-menu .menu-heading .menu-cluster'); if (head?.trim() !== `in ${cluster}`) throw new Error(`the menu says "${menu.heads[0]}", not that it is in ${cluster}`); };
  const problems = async () => { await page.click('.rail-button[data-section="problems"]'); await page.waitFor('#main .problem-row'); };
  const problem = async name => { await says(await rightClick('#main .problem-row strong', name), 'prod'); };
  const fleet = async () => { await ui.openView('Fleet'); await page.waitFor('#main .fleet-cell'); await page.type('#main .fleet-search', 'leaky-app', { clear: true }); };

  await ui.click('.context-choice strong', 'staging'); await front('staging');
  await page.press('Control+t'); await ui.click('#switcher-list .switcher-main strong', 'prod'); await front('production');
  await page.click('#pin-context'); await page.waitFor('#context-favorites [data-name="prod"]');

  await check('Restart from a prod Problems row', { go: problems, name: 'deployments/leaky-app', wrote: /^PATCH/, act: async () => { await problem('leaky-app'); await choose('Restart'); } });
  await check('Logs from a prod Problems row', { go: problems, name: 'checkout-7c9d4f6b8-m8z3k', act: async () => { await problem('checkout-7c9d4f6b8-m8z3k'); await choose('Previous logs'); } });
  await page.eval(`document.querySelector('#dock-close').click()`);
  await check('Evict from a prod Problems row asks the production guard first', { go: problems, act: async () => {
    await problem('checkout-7c9d4f6b8-m8z3k'); await choose('Evict'); await page.waitFor('.guard-dialog[open]');
    const said = await page.text('.guard-dialog'); if (!said.includes('checkout-7c9d4f6b8-m8z3k')) throw new Error(`the guard asks for something else: ${said}`);
    await page.press('Escape'); await ui.until(() => page.count('.guard-dialog'), count => !count);
  } });
  await check('Delete from a prod Problems row brings prod to the front and asks there', { go: problems, ends: 'production', act: async () => { await problem('limitrange-refused'); await choose('Delete'); await front('production'); await page.waitFor('.guard-dialog[open]'); await page.press('Escape'); } });
  await check('Scale from a prod Problems row', { go: problems, name: 'deployments/limitrange-refused', ends: 'production', act: async () => { await problem('limitrange-refused'); await choose('Scale'); await page.waitFor('#action-dialog[open]'); } });
  await check('Open details from a prod Problems row', { go: problems, name: 'deployments/limitrange-refused', ends: 'production', act: async () => { await problem('limitrange-refused'); await choose('Open details'); await ui.drawerShows('limitrange-refused'); } });
  await check('Open in a new tab from a prod Fleet cell', { go: fleet, name: 'deployments/leaky-app', ends: 'production', act: async () => { const before = (await tabs()).length; await rightClick('#main td.fleet-cell[data-focus$="|prod"] .fleet-tags', /./); await choose('Open in a new tab'); await ui.drawerShows('leaky-app'); if ((await tabs()).length !== before + 1) throw new Error(`${(await tabs()).length} tabs, not one more than ${before}`); } });
  await check('Refresh on the prod tab', { go: async () => {}, name: '/api/v1/', ends: 'production', act: async () => { await rightClick('#tabbar .tab', /prod/); await choose('Refresh'); } });
  await check('Check my access on the prod pin', { go: async () => {}, name: 'selfsubjectaccessreviews', ends: 'production', act: async () => { await rightClick('#context-favorites [data-name="prod"]', /^$/); await choose('Check my access'); await page.waitFor('#settings-access'); } });
  try {
    await staging(); await rightClick('#tabbar .tab', /prod/); await choose("Close this cluster's tabs"); await gone();
    const left = await ui.until(tabs, titles => !titles.length); // with one cluster open the tabs do not name it
    if (left.length) throw new Error(`tabs left: ${left.join(', ')}`);
    await front('staging'); done.push("Close this cluster's tabs on a prod tab");
    await rightClick('#context-favorites [data-name="prod"]', /^$/); await choose('Unpin');
  } catch (error) { failures.push(`[menus] Close this cluster's tabs on a prod tab: ${error.message}`); }
  await ui.until(() => page.count('#context-favorites [data-name]'), count => !count);
  return { failures, done };
}

// The smallest usual window: most rows have no room for their menu below or above. Opened by ⋮ or with the
// right button it is whole all the same, and a second click in the same place chooses nothing of it.
async function low(page) {
  const failures = []; const done = [];
  const { ui, read, rules } = menus(page);
  for (const view of ['Pods', 'Nodes', 'Persistent Volume Claims']) {
    await ui.openView(view); await page.waitFor('#main tbody td.name');
    const rows = await page.eval(`[...document.querySelectorAll('#main tbody tr[data-key]')].map(row => {
      const middle = node => { const box = node.getBoundingClientRect(); return { x: Math.round(box.left + Math.min(box.width / 2, 60)), y: Math.round(box.top + box.height / 2) }; };
      return { name: row.querySelector('td.name').textContent, dots: middle(row.querySelector('.row-menu')), at: middle(row.querySelector('td.name')) };
    }).filter(row => row.dots.y > 0 && row.dots.y < innerHeight - 40 && document.elementFromPoint(row.dots.x, row.dots.y)?.closest('.row-menu'))`);
    const wrong = [];
    for (const row of rows) for (const [how, at, options] of [['⋮', row.dots, {}], ['the right button', row.at, { button: 'right' }]]) {
      await page.mouse(at.x, at.y, options);
      try {
        await rules(at); const menu = await read();
        const cut = menu.labels.filter((label, index) => menu.bottoms[index] > menu.bottom + 1 || menu.tops[index] < menu.top - 1);
        if (cut.length) throw new Error(`the menu hides ${cut.join(', ')}`);
        const under = await page.eval(`document.elementFromPoint(${at.x}, ${at.y})?.closest('.popup-menu')?.innerText || ''`);
        if (under) throw new Error('the menu lies over the place that was clicked');
      } catch (error) { wrong.push(`${row.name} at ${at.y} with ${how}: ${error.message.split(':')[0]}`); }
      await page.press('Escape');
    }
    if (!rows.length) wrong.push('no row with ⋮ is on screen');
    if (wrong.length) failures.push(`[menus] ${view} in a low window: ${wrong.length} of ${rows.length * 2} menus: ${wrong.slice(0, 4).join(' | ')}`); else done.push(`${view} in a low window (${rows.length} rows)`);
  }
  return { failures, done };
}

export const scenarios = [{ name: 'menus', run: helper }, { name: 'menus', run: place }, { name: 'menus', run: objects }, { name: 'menus', launch: { width: 1280, height: 752 }, run: low }, { name: 'menus', clusters: 2, run }, { name: 'menus', clusters: 2, run: across }];
