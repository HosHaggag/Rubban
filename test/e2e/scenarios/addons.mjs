// The add-ons against the products the fake cluster runs: what an existing user finds after the update,
// the hint and the badge, adding and removing, a view whose add-on is not in the sidebar, what may not be
// read, a row action of the catalog, the page of SeaweedFS and a console in the browser. And that nothing
// else depends on it: without Argo CD in the sidebar its applications are where they always were.
import { sleep } from '../cdp.mjs';
import { drive, cluster } from '../drive.mjs';

const NAME = 'fakeapi';

async function run(page, { url, apiUrl, stack }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[addons] ${text}`);
  const step = async (label, check) => { try { const before = failures.length; await check(); if (failures.length === before) done.push(label); } catch (error) { fail(`${label}: ${error.message}`); } };
  const { click, until, openView, addonEntry } = drive(page);
  const headers = () => ({ 'X-Rubban-Token': stack.token, 'Content-Type': 'application/json' });
  const rubban = async (path, options = {}) => (await fetch(url + path, { headers: headers(), ...options })).json();
  const chosen = async () => (await rubban('api/preferences')).addonsByContext?.[NAME] || null;
  const fault = async query => { const res = await fetch(`${apiUrl}/_fakeapi/faults?${query}`, { method: 'POST' }); if (!res.ok) throw new Error(`fault ${query}: HTTP ${res.status}`); };
  const text = selector => page.eval(`[...document.querySelectorAll(${JSON.stringify(selector)})].map(node => node.textContent.replace(/\\s+/g, ' ').trim()).join(' | ')`);
  const expect = async (what, read, ok, timeout) => { const now = await until(read, ok, { timeout }); if (!ok(now)) throw new Error(`${what}: ${JSON.stringify(now)}`); return now; };
  const group = () => page.eval(`[...document.querySelectorAll('#navigation [data-group="addons"] + .nav-children .nav-label')].map(node => node.textContent)`);
  const badge = () => text('#navigation [data-section="addons"] .nav-badge, #navigation [data-group="addons"] .nav-badge');
  const hint = () => text('.addon-line .callout > span');
  // The page as a new start finds it, with this choice for the cluster and these values in the browser's memory.
  async function start(choice, remembered = {}) {
    await page.eval('localStorage.clear()'); // the browser would bring back what the server forgets
    await page.goto('about:blank');
    await stack.clearUiState();
    if (Object.keys(remembered).length) await rubban('api/ui-state', { method: 'PUT', body: JSON.stringify({ set: remembered }) });
    await stack.setAddons(NAME, choice);
    await page.goto(url);
    await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 30000 });
    if (!remembered['rubban.tabs']) await page.click('.context-choice');
    await page.waitForFunction(`document.querySelector('#main h1')?.textContent && document.querySelector('#connection-dot').classList.contains('connected')`, { timeout: 20000 });
  }
  const tabOf = (section, title, trail) => ({ 'rubban.tabs': { active: 1, tabs: [{ context: NAME, namespace: '*', section: 'overview', title: 'Overview', trail: [] }, { context: NAME, namespace: '*', section, title, trail }] } });
  const open = async () => { await page.click(await addonEntry('none', 'addons')); await page.waitFor('.addon-groups .addon-row'); };
  const row = id => `.addon-row[data-addon="${id}"]`;
  const buttonOf = (id, label) => page.eval(`(() => { const node = [...document.querySelectorAll('${row(id)} button')].find(node => node.textContent === ${JSON.stringify(label)}); if (!node) return false; node.click(); return true; })()`).then(ok => { if (!ok) throw new Error(`${id} has no ${label}`); });
  const place = id => page.eval(`document.querySelector('${row(id)}')?.closest('section').querySelector('h2, h3').textContent`);

  await step('Argo CD and RabbitMQ stay in the sidebar of a user from before there were add-ons', async () => {
    await start(null, { ...tabOf('argocd', 'Argo CD · Manage', ['Argo CD']), 'rubban.nav.open': ['argocd'] });
    await expect('the choice written down', chosen, choice => choice?.added?.length === 2);
    if (JSON.stringify(await chosen()) !== '{"added":["argocd","rabbitmq"]}') fail(`written down: ${JSON.stringify(await chosen())}`);
    await expect('the sidebar', group, labels => ['Argo CD', 'Manage', 'RabbitMQ', 'All add-ons'].every(label => labels.includes(label)));
    if (await page.count('.addon-line .callout')) fail('Manage says that Argo CD is not in the sidebar');
    if (await text('#navigation [aria-current="page"]') !== 'Manage') fail(`selected: ${await text('#navigation [aria-current="page"]')}`);
  });

  await step('a first look that could not read everything does not take RabbitMQ away', async () => {
    // What the server answers while the cluster's Services and workloads cannot be read: only what is known by its kinds.
    const { identifier } = await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `try { window.__blind = !sessionStorage.sees; } catch { /* about:blank */ } const ask = window.fetch; window.fetch = async (...args) => { const answer = await ask(...args); if (!window.__blind || !String(args[0]?.url || args[0]).includes('/api/addons?')) return answer; const scan = await answer.json(); delete scan.found.rabbitmq; return new Response(JSON.stringify({ ...scan, partial: true, unread: true, notes: ['Services could not be read'] }), { status: 200, headers: { 'Content-Type': 'application/json' } }); };` });
    const both = choice => ['argocd', 'rabbitmq'].every(id => choice?.added?.includes(id));
    try {
      await start(null);
      await expect('the choice after half a look', chosen, choice => choice?.added?.join() === 'argocd');
      await page.eval('window.__blind = false'); await openView('Events');
      await expect('the choice once the cluster answers', chosen, both);
      await expect('the sidebar', group, labels => labels.includes('RabbitMQ'));
      await start(null);
      await expect('the choice after half a look', chosen, choice => choice?.added?.join() === 'argocd');
      await page.eval(`sessionStorage.sees = 1`); await sleep(1000); await page.send('Page.reload');
      await expect('the choice after another start', chosen, both, 20000);
    } finally { await page.eval('sessionStorage.clear()'); await page.send('Page.removeScriptToEvaluateOnNewDocument', { identifier }); }
    await start(null); await expect('the choice', chosen, both);
  });

  await step('after a start the sidebar is right at once and does not change any more', async () => {
    const { identifier } = await page.send('Page.addScriptToEvaluateOnNewDocument', { source: `window.__sidebar = []; document.addEventListener('DOMContentLoaded', () => { const nav = document.querySelector('#navigation'); new MutationObserver(() => { const now = [...nav.querySelectorAll('.nav-label')].map(node => node.textContent).join(', '); if (now !== window.__sidebar.at(-1)) window.__sidebar.push(now); }).observe(nav, { childList: true, subtree: true }); });` });
    await page.send('Page.reload');
    await expect('the badge', badge, now => now === '6', 20000);
    await sleep(1000);
    const seen = await page.eval('window.__sidebar');
    await page.send('Page.removeScriptToEvaluateOnNewDocument', { identifier });
    if (seen.length !== 1) fail(`the sidebar was drawn ${seen.length} times: ${seen.join(' // ')}`);
  });

  await step('the hint names what was found, and Not now silences it and the badge', async () => {
    await click('#navigation .nav-item', 'Overview');
    const said = await expect('the hint', hint, Boolean, 20000);
    if (said !== 'Rubban has pages for SeaweedFS, Prometheus Operator, Grafana and 3 more that run in this cluster.') fail(`the hint says "${said}"`);
    await click('.addon-line button', 'Not now');
    await expect('the hint after Not now', hint, now => !now);
    if (await badge()) fail(`the badge still says ${await badge()}`);
    const { seen } = await chosen();
    if (seen?.length !== 6) fail(`seen: ${JSON.stringify(seen)}`);
  });

  await step('without Argo CD in the sidebar its applications are on Problems, the Timeline and under Custom Resources', async () => {
    await start({ added: [] });
    await page.click('.rail-button[data-section="problems"]');
    await expect('Problems', () => text('.problem-row'), now => /billing/.test(now) && /storefront/.test(now), 20000);
    await openView('Timeline'); await click('.tl-range', '7d');
    await expect('the Timeline', () => text('.tl-entry'), now => /Argo CD (synced|deployed)/.test(now), 20000);
    for (const id of ['custom', 'crd:argoproj.io']) await page.click(`#navigation [data-group="${id}"]`);
    await page.click('#navigation [data-resource="applications.argoproj.io"]');
    await expect('the list of applications', () => text('#main tbody td.name'), now => /guestbook/.test(now));
    if (await page.count('.addon-line .callout')) fail('a kind opened under Custom Resources says that Argo CD is not in the sidebar');
  });

  await step('a view of an add-on that is not in the sidebar works, says so, and adds it in place', async () => {
    await openView('Argo CD · Manage');
    await expect('the applications', () => text('#main tbody td.name'), now => /guestbook/.test(now));
    if (await text('.addon-line .callout > span') !== 'Argo CD is not in this cluster’s sidebar.') fail(`the line says "${await text('.addon-line')}"`);
    await page.eval(`document.querySelector('#main h1').dataset.mark = 'mine'`);
    await click('.addon-line button', 'Add to the sidebar');
    await expect('the line after Add', () => page.count('.addon-line .callout'), count => !count);
    if (!await page.count('#main h1[data-mark="mine"]')) fail('Add to the sidebar drew the page again');
    await expect('the sidebar', group, labels => labels[0] === 'Argo CD');
  });

  await step('Add and Remove move a row in place: the page, the scroll position and the keyboard stay', async () => {
    await start({ added: [], removed: ['grafana'] });
    await open();
    if (await place('seaweedfs') !== 'Found in this cluster' || await place('flux') !== 'GitOps and delivery') fail(`SeaweedFS is under ${await place('seaweedfs')}, Flux under ${await place('flux')}`);
    if (!/Removed by you/.test(await text(row('grafana')))) fail('Grafana does not say that it was removed');
    await page.eval(`(document.querySelector('.addons-page').dataset.mark = 'mine', document.querySelector('#main').scrollTop = 120)`);
    await buttonOf('seaweedfs', 'Add');
    await expect('SeaweedFS after Add', () => place('seaweedfs'), now => now === 'Added');
    const after = await page.eval(`({ same: document.querySelector('.addons-page').dataset.mark, top: document.querySelector('#main').scrollTop, focus: document.activeElement.getAttribute('aria-label') })`);
    if (after.same !== 'mine' || after.top !== 120 || after.focus !== 'Open SeaweedFS') fail(`after Add: ${JSON.stringify(after)}`);
    await expect('the sidebar', group, labels => labels.includes('SeaweedFS'));
    await click('.addon-groups button', 'Add all 6');
    await expect('Loki after Add all', () => place('loki'), now => now === 'Added');
    if (await place('grafana') !== 'Found in this cluster') fail('Add all took one that the user had removed');
    await buttonOf('loki', 'Remove');
    await expect('Loki after Remove', () => place('loki'), now => now === 'Found in this cluster');
    if (await page.eval(`document.activeElement.getAttribute('aria-label')`) !== 'Add Loki') fail('the keyboard did not go with the row');
    await expect('the sidebar without Loki', group, labels => !labels.includes('Loki') && labels.includes('cert-manager'));
  });

  await step('what the Add-ons page has shown is not pointed out again', async () => {
    await start({ added: ['argocd'] });
    await expect('the badge', badge, now => now === '7', 20000);
    await open();
    await page.click('#refresh'); await page.waitFor('.addon-groups .addon-row'); await sleep(500);
    if (await badge() !== '7') fail('Refresh on the page counted as leaving it');
    await click('#navigation .nav-item', 'Overview');
    await expect('the badge after the page', badge, now => !now);
    if (await hint()) fail(`the overview says "${await hint()}"`);
    await open();
  });

  await step('a filter leaves what matches, and says when nothing does', async () => {
    await page.type('.addon-filter input', 'kafka', { clear: true });
    await expect('the rows', () => text('.addon-row .addon-name strong'), now => now === 'Strimzi');
    await page.type('.addon-filter input', 'no such thing', { clear: true });
    await expect('the note', () => text('.addon-groups .list-note'), now => /No add-on matches/.test(now));
    await page.type('.addon-filter input', ' ', { clear: true });
  });

  await step('what may not be listed is one note, and what is found another way is still found', async () => {
    await fault('status=403&resource=services&for=120s');
    await click('.page-heading button', '↻ Look again');
    await expect('the notes', () => text('.addon-note p'), now => /may not list Services/.test(now) && !now.includes(' | '), 20000);
    if (await place('grafana') !== 'Found in this cluster') fail('Grafana was not found by its Deployment');
    if (!/Not found where Rubban could look/.test(await text(row('flux')))) fail(`Flux says "${await text(row('flux'))}"`);
    await fault('clear=1');
    await click('.addon-note button', '↻ Look again');
    await expect('the notes after another look', () => page.count('.addon-note'), count => !count, 20000);
  });

  const forwards = async () => (await rubban('api/forwards')).items.map(item => item.name);
  await step('Remove closes the console of the add-on and its port forward', async () => {
    await buttonOf('seaweedfs', 'Add');
    await expect('SeaweedFS', () => place('seaweedfs'), now => now === 'Added');
    await page.click(await addonEntry('seaweedfs', 'console', 'seaweedfs/admin'));
    await expect('the console', () => text('.console-status'), now => now === 'Signed in as files-admin', 30000);
    if (await text('#tabbar .tab.active .tab-title') !== 'SeaweedFS admin dashboard') fail(`the tab says "${await text('#tabbar .tab.active .tab-title')}"`);
    await open();
    await buttonOf('seaweedfs', 'Remove');
    await expect('the port forwards', forwards, names => !names.includes('seaweedfs-admin'));
    if (await page.count('.console-box')) fail('its frame is still there');
    await buttonOf('seaweedfs', 'Add');
  });

  await step('the page of SeaweedFS: its numbers, and without them what is missing for them', async () => {
    const tiles = () => text('.addon-tiles .card');
    await page.click(await addonEntry('seaweedfs', 'addon', 'seaweedfs'));
    const said = await expect('the tiles', tiles, now => /seaweedfs-master-0/.test(now) && /24 of 40 slots/.test(now), 20000);
    if (await page.count('.addon-tiles .card.bad') !== 1 || !/Under-replicated1/.test(said)) fail(`the tiles: ${said}`);
    await fault('status=403&resource=pods&for=120s');
    await click('.page-heading button', '↻ Refresh');
    await expect('the page without its pods', () => text('.addon-installation .callout'), now => /[Pp]ods/.test(now), 20000);
    if (await tiles()) fail('there are tiles without numbers');
    if (!/seaweedfs-filer/.test(await text('.addon-installation table'))) fail('the components are gone as well');
    await fault('clear=1');
  });

  await step('Renew now on a Certificate asks cert-manager for it, with the add-on in the sidebar or not', async () => {
    await start({ added: [] });
    const api = cluster(apiUrl); const path = '/apis/cert-manager.io/v1/namespaces/certs/certificates/shop-web';
    const issuing = async () => (await api.get(path)).status.conditions.find(condition => condition.type === 'Issuing');
    if ((await issuing())?.status === 'True') throw new Error('the Certificate is being issued already');
    await openView('cert-manager Certificates');
    await click('#main tbody td.name', 'shop-web', { button: 'right' });
    await click('.popup-menu .menu-item', '↻Renew now');
    const now = await expect('the Certificate', issuing, condition => condition?.status === 'True', 20000);
    if (now.reason !== 'ManuallyTriggered') fail(`the condition: ${JSON.stringify(now)}`);
    await expect('the toast', () => text('#toast-region .toast'), said => /Renewal requested\./.test(said));
  });

  await step('a console in the browser goes through one port forward, however often it is opened', async () => {
    await openView('Alloy UI');
    await page.eval(`(window.__opened = [], window.open = address => { window.__opened.push(address); })`);
    for (const times of [1, 2]) {
      await click('.addon-row button', '↗ Open in browser');
      await expect(`the browser, opened ${times} times`, () => page.eval('window.__opened.length'), count => count === times, 20000);
    }
    const [first, second] = await page.eval('window.__opened');
    if (first !== second || !/^http:\/\/localhost:\d+\/$/.test(first)) fail(`opened ${first} and ${second}`);
    if (!(await fetch(first)).ok) fail(`${first} does not answer`);
    if ((await forwards()).filter(name => name === 'alloy').length !== 1) fail(`the port forwards: ${(await forwards()).join(', ')}`);
  });

  await step('an add-on that is not in the cluster says so and what it is looked for by', async () => {
    await start({ added: ['keda'] });
    await page.click(await addonEntry('none', 'addon', 'keda'));
    await expect('the page of KEDA', () => text('#main'), now => /KEDA was not found in this cluster\./.test(now) && /API group keda\.sh/.test(now), 20000);
  });

  // The other scenarios find every add-on in the sidebar.
  await page.goto('about:blank');
  await stack.setAddons(NAME, { added: await stack.findAddons(NAME) });
  await page.goto(url);
  return { failures, done };
}

export const scenarios = [{ name: 'addons', run }];
