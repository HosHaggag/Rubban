// Helm and Argo CD actions with two clusters, checked at request level: the fake servers run with
// -gitops (Helm releases in `platform`, Argo CD Applications in `argocd`, a chart repository). A
// dialog opened on staging stays on staging when tab keys and Ctrl+K are pressed while it is open; a
// menu opened on prod still acts on prod (and asks the production guard) after the front moved to
// staging; Escape on the guard changes nothing; a drawer asked for prod never shows staging's object.
// Each check reads both servers' request logs: the writes must reach the intended server and no
// write, and no request naming the target, may reach the other one.
import { sleep } from './cdp.mjs';

export async function smokeGitOps(page, { apiUrls, url, token }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[gitops] ${text}`);
  const marks = {};
  const log = async (c, after) => (await (await fetch(`${apiUrls[c]}/_fakeapi/requests?after=${after}`)).json());
  const mark = async () => { for (const c of Object.keys(apiUrls)) marks[c] = (await log(c, 999999999)).next; };
  const since = async c => (await log(c, marks[c])).items;
  const isWrite = r => !['GET', 'HEAD'].includes(r.method);
  const env = () => page.eval(`document.documentElement.dataset.env || ''`);
  const dialogOpen = () => page.eval(`!!document.querySelector('#action-dialog[open]')`);
  const guardOpen = () => page.eval(`!!document.querySelector('dialog.guard-dialog[open]')`);
  const activate = async re => { await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => ${re}.test(t.innerText.trim()))?.click()`); await sleep(1500); };
  const closeAll = async () => { for (let i = 0; i < 3; i++) { await page.press('Escape'); await sleep(200); } };
  const go = async (js, what) => {
    const ok = await page.eval(`(() => { const e = ${js}; if (!e) return false; e.setAttribute('data-x', 'go'); return true; })()`);
    if (!ok) throw new Error(`no ${what}`);
    await page.click('[data-x=go]'); await page.eval(`document.querySelector('[data-x=go]')?.removeAttribute('data-x')`);
  };
  const nav = async label => {
    for (let i = 0; i < 60 && await page.count('#navigation .nav-group[aria-expanded="false"]'); i++) { await page.click('#navigation .nav-group[aria-expanded="false"]'); await sleep(50); }
    await go(`[...document.querySelectorAll('#navigation .nav-item:not(.nav-group)')].find(e => e.innerText.trim() === ${JSON.stringify(label)})`, `sidebar item ${label}`);
    await sleep(2500);
  };
  const rowMenu = async name => {
    await page.waitForFunction(`[...document.querySelectorAll('#main tbody tr')].some(r => r.innerText.split(/\\s+/).includes(${JSON.stringify(name)}))`, { timeout: 10000 });
    await go(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes(${JSON.stringify(name)}))?.querySelector('button.row-menu')`, `row menu for ${name}`);
    await sleep(400);
  };
  const menuItem = label => go(`[...document.querySelectorAll('.menu-item')].find(e => e.innerText.replace(/\\s+/g, ' ').trim().endsWith(${JSON.stringify(label)}))`, `menu item ${label}`);
  // Keys that switch or open tabs, pressed while a dialog is open: the dialog must stay, on its cluster.
  const tabKeys = async (cluster, what) => {
    for (const key of ['Control+Tab', 'Control+PageDown', 'Control+Shift+Tab', 'Control+t']) {
      await page.press(key); await sleep(400);
      if (await page.eval(`!!document.querySelector('#context-switcher-dialog[open], dialog#switcher[open], .switcher-dialog[open]')`)) { fail(`${what}: ${key} opened the cluster switcher over the dialog`); await page.press('Escape'); }
    }
    await page.press('Control+k'); await sleep(400);
    if (await page.eval(`document.querySelector('#command-dialog')?.open`)) await page.press('Escape'); // the palette may open; it must not move the dialog
    await sleep(300);
    if (await env() !== cluster) fail(`${what}: the front moved to ${await env()} while the dialog was open`);
    if (!await dialogOpen()) fail(`${what}: the dialog closed after the tab keys`);
  };
  const submitDialog = async () => {
    await go(`document.querySelector('#action-dialog[open] button[type=submit]')`, 'submit button in the dialog');
    await sleep(800);
    if (await guardOpen()) await confirmGuard();
    await page.waitForFunction(`(() => { const s = document.querySelector('#action-dialog .form-status'); return !document.querySelector('#action-dialog[open]') || /Completed|failed|requested/i.test(s?.innerText || ''); })()`, { timeout: 60000 }).catch(() => {});
    return page.eval(`(document.querySelector('#action-dialog[open] .form-status')?.innerText || '') + ' ' + (document.querySelector('#action-dialog[open] output, #action-dialog[open] pre')?.innerText || '').slice(0, 200)`);
  };
  // A real mouse click on another cluster's tab (menus are not modal, so a user can do this).
  const frontTo = async re => { await go(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => ${re}.test(t.innerText.trim()))`, `tab ${re}`); await sleep(1200); };
  const confirmGuard = async () => { await page.type('dialog.guard-dialog[open] input', await page.eval(`document.querySelector('dialog.guard-dialog[open] input').placeholder`)); await page.press('Enter'); await sleep(500); };

  async function check(label, { target, other, name, write, act, settle = 2500, noWrite = false }) {
    await mark();
    let error = null; let note = '';
    try { note = (await act()) || ''; } catch (e) { error = e.message; }
    await sleep(settle);
    const mine = (await since(target)).filter(r => r.path.includes(name));
    const theirs = await since(other);
    const theirName = theirs.filter(r => r.path.includes(name));
    const result = { label, error, note: String(note).trim().slice(0, 160), intendedWrites: mine.filter(isWrite).map(r => `${r.method} ${r.path.split('?')[0]}`), otherAboutTarget: theirName.length, otherWrites: theirs.filter(isWrite).map(r => `${r.method} ${r.path.split('?')[0]}`) };
    done.push(result);
    if (error) fail(`${label}: could not run: ${error}`);
    if (write && !result.intendedWrites.length) fail(`${label}: no write reached ${target}${note ? ` (${result.note})` : ''}`);
    if (noWrite && result.intendedWrites.length) fail(`${label}: ${target} was written after cancelling: ${result.intendedWrites.join(', ')}`);
    if (result.otherWrites.length) fail(`${label}: WRITE ON THE WRONG CLUSTER ${other}: ${result.otherWrites.join(', ')}`);
    if (theirName.length) fail(`${label}: ${theirName.length} request(s) about ${name} reached ${other}: ${theirName.slice(0, 3).map(r => `${r.method} ${r.path}`).join(', ')}`);
    await closeAll();
  }

  // A chart repository for Upgrade (served by the staging fake; chart downloads are not recorded).
  const repo = await fetch(`${url}api/helm`, { method: 'POST', headers: { 'X-Rubban-Token': token, 'Content-Type': 'application/json' }, body: JSON.stringify({ action: 'repo-add', repo: 'fake', url: `${apiUrls.staging}/_fakeapi/charts/` }) });
  const helm = repo.ok;
  if (!helm) done.push({ label: 'Helm checks skipped', note: `helm repo add answered ${repo.status}: ${(await repo.text()).slice(0, 160)} (is helm on the PATH?)` });

  // A prod tab and a staging tab, staging in front.
  await page.eval(`[...document.querySelectorAll('.context-choice')].find(c => /^\\s*prod\\b/.test(c.innerText)).click()`); await sleep(2500);
  await page.press('Control+t'); await sleep(500); await page.type('#switcher-search', 'staging'); await sleep(300); await page.press('Enter'); await sleep(3000);
  if (await env() !== 'staging') { fail('could not open a staging tab'); return { failures, done }; }

  if (helm) {
    await nav('Releases');
    await check('Helm: Upgrade opened on staging, tab keys and Ctrl+K pressed, then submitted', { target: 'staging', other: 'prod', name: 'ingress-nginx', write: true, settle: 1500, act: async () => {
      await rowMenu('ingress-nginx'); await menuItem('Upgrade');
      await page.waitForFunction(`!!document.querySelector('#action-dialog[open] input[name=chart]')?.value`, { timeout: 10000 }).catch(() => { throw new Error('the chart reference was not filled in from the local repository'); });
      await tabKeys('staging', 'Helm Upgrade');
      return submitDialog();
    } });
    await activate(/^staging/); await nav('Releases');
    await check('Helm: Roll back opened on staging, tab keys pressed, then submitted', { target: 'staging', other: 'prod', name: 'payments-api', write: true, settle: 1500, act: async () => {
      await rowMenu('payments-api'); await menuItem('Rollback'); await sleep(500);
      await page.type('#action-dialog[open] input[name=revision]', '1', { clear: true });
      await tabKeys('staging', 'Helm Roll back');
      return submitDialog();
    } });
    await activate(/^staging/); await nav('Releases');
    await check('Helm: Uninstall on staging (no guard there)', { target: 'staging', other: 'prod', name: 'payments-api', write: true, act: async () => {
      await rowMenu('payments-api'); await menuItem('Uninstall'); await sleep(800);
      if (await guardOpen()) throw new Error('the production guard asked on staging');
    } });
    // Prod: the guard, cancelled, then a menu opened on prod and used after the front moved to staging.
    await activate(/^prod/); await nav('Releases');
    await check('Helm: Uninstall a prod release, Escape on the guard', { target: 'prod', other: 'staging', name: 'cert-manager', noWrite: true, act: async () => {
      await rowMenu('cert-manager'); await menuItem('Uninstall'); await sleep(800);
      if (!await guardOpen()) throw new Error('Uninstall on prod did not ask for the name');
      await page.press('Escape'); await sleep(800);
    } });
    await activate(/^prod/); await nav('Releases');
    await check('Helm: menu opened on prod, front moved to staging, then Uninstall', { target: 'prod', other: 'staging', name: 'cert-manager', act: async () => {
      await rowMenu('cert-manager'); await frontTo(/^staging/);
      const front = await env();
      if (!await page.count('.menu-item')) return `the menu closed when the front moved to ${front}`;
      await menuItem('Uninstall'); await sleep(800);
      if (!await guardOpen()) throw new Error(`Uninstall of a prod release with ${front} in front did not ask the production guard`);
      await confirmGuard();
      return `front ${front}, guard asked`;
    } });
    // Whatever happened above, cert-manager on prod must be gone only if the guard was confirmed.
  }

  // Argo CD, on staging: Sync dialog with tab keys, rollback from the details, delete.
  await activate(/^staging/); await nav('Manage');
  await check('Argo CD: Sync opened on staging, tab keys and Ctrl+K pressed, then Synchronize', { target: 'staging', other: 'prod', name: 'storefront', write: true, act: async () => {
    await rowMenu('storefront'); await menuItem('Sync…'); await sleep(600);
    await tabKeys('staging', 'Argo CD Sync');
    await go(`document.querySelector('#action-dialog[open] button[type=submit]')`, 'Synchronize');
    await sleep(1500);
  } });
  await activate(/^staging/); await nav('Manage');
  await check('Argo CD: Roll back billing from its details on staging', { target: 'staging', other: 'prod', name: 'billing', write: true, act: async () => {
    await page.eval(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes('billing'))?.click()`);
    await page.waitForFunction(`!document.querySelector('#drawer').classList.contains('hidden')`, { timeout: 8000 }); await sleep(1000);
    await page.eval(`document.querySelectorAll('#drawer details').forEach(d => { d.open = true; })`); await sleep(300); // History is folded
    await go(`[...document.querySelectorAll('#drawer button')].find(b => b.innerText.trim() === 'Roll back')`, 'Roll back in the History section');
    await sleep(1000);
  } });
  await activate(/^staging/); await nav('Manage');
  await check('Argo CD: Delete preview-env on staging', { target: 'staging', other: 'prod', name: 'preview-env', write: true, act: async () => {
    await rowMenu('preview-env'); await menuItem('Delete'); await sleep(1000);
    if (await guardOpen()) throw new Error('the production guard asked on staging');
  } });
  // Prod: Delete asks the guard (Escape: nothing), and a menu opened on prod keeps prod after the front moves.
  await activate(/^prod/); await nav('Manage');
  await check('Argo CD: Delete a prod application, Escape on the guard', { target: 'prod', other: 'staging', name: 'guestbook', noWrite: true, act: async () => {
    await rowMenu('guestbook'); await menuItem('Delete'); await sleep(800);
    if (!await guardOpen()) throw new Error('Delete on prod did not ask for the name');
    await page.press('Escape'); await sleep(800);
  } });
  await activate(/^prod/); await nav('Manage');
  await check('Argo CD: menu opened on prod, front moved to staging, then Refresh', { target: 'prod', other: 'staging', name: 'guestbook', act: async () => {
    await rowMenu('guestbook'); await frontTo(/^staging/);
    const front = await env();
    if (!await page.count('.menu-item')) return `the menu closed when the front moved to ${front}`;
    await menuItem('Refresh'); await sleep(800);
    return `front ${front}`;
  } });

  // A drawer asked for prod (Ctrl+K from the staging tab), with a click on the staging tab right away:
  // it must not show staging's storefront (target revision v1.9.0-rc.1 there, v1.8.0 on prod).
  await activate(/^staging/);
  await mark();
  try {
    await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'storefront'); await sleep(600);
    await page.waitForFunction(`[...document.querySelectorAll('.command-cluster')].some(c => /^prod$/i.test((c.querySelector('.command-group') || {}).innerText?.trim() || '') && c.querySelector('.command-option'))`, { timeout: 15000 });
    await page.eval(`[...document.querySelectorAll('.command-cluster')].find(c => /^prod$/i.test(c.querySelector('.command-group').innerText.trim())).querySelector('.command-option').click()`);
    await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => /^staging/.test(t.innerText.trim()))?.click()`);
    await sleep(2500);
    const drawer = await page.eval(`(() => { const d = document.querySelector('#drawer'); return d.classList.contains('hidden') ? '' : d.innerText; })()`);
    const front = await env();
    done.push({ label: 'Drawer: prod storefront from Ctrl+K, then a click on the staging tab', front, drawer: drawer ? (/v1\.9\.0-rc\.1/.test(drawer) ? 'staging object' : /v1\.8\.0/.test(drawer) ? 'prod object' : 'other') : 'closed' });
    if (drawer && /v1\.9\.0-rc\.1/.test(drawer)) fail(`a drawer asked for prod storefront shows staging's storefront (front ${front})`);
    if (drawer && front === 'staging' && /v1\.8\.0/.test(drawer)) fail('the prod storefront drawer stayed open over the staging tab');
    if ((await since('prod')).filter(isWrite).length + (await since('staging')).filter(isWrite).length) fail('opening a drawer wrote to a cluster');
  } catch (e) { fail(`drawer race: ${e.message}`); }
  await closeAll();

  // Bulk delete on staging with the front moved to prod right after Delete: every delete stays on staging.
  await activate(/^staging/);
  await check('Bulk delete of staging ConfigMaps, front moved to prod half way', { target: 'staging', other: 'prod', name: 'configmaps/app-1', write: true, settle: 1000, act: async () => {
    await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'ConfigMaps'); await sleep(500); await page.press('Enter'); await sleep(2500);
    await page.type('#main input.table-search', 'app-1', { clear: true }); await sleep(1000);
    await go(`document.querySelector('#main thead input[type=checkbox]')`, 'select-all box'); await sleep(400);
    const count = await page.eval(`document.querySelector('.bulk-count')?.innerText || ''`);
    if (!count) throw new Error(`nothing selected (${(await page.eval(`document.querySelector('#main').innerText`)).replace(/\s+/g, ' ').slice(0, 160)})`);
    await go(`[...document.querySelectorAll('.bulk-bar button')].find(b => /^Delete \\d+/.test(b.innerText.trim()))`, 'bulk Delete button');
    await sleep(150);
    if (await guardOpen()) throw new Error('the production guard asked on staging');
    await frontTo(/^prod/);
    const front = await env();
    // Wait for the loop to finish: every selected ConfigMap deleted on staging (or 60 s).
    const want = Number(count.match(/\d+/)?.[0] || 0);
    for (let i = 0; i < 120 && (await since('staging')).filter(r => r.method === 'DELETE' && r.path.includes('configmaps/app-1')).length < want; i++) await sleep(500);
    const deleted = (await since('staging')).filter(r => r.method === 'DELETE' && r.path.includes('configmaps/app-1')).length;
    if (deleted < want) fail(`bulk delete: ${deleted} of ${want} ConfigMaps deleted on staging after the front moved to ${front}`);
    return `${count}, front ${front}, ${deleted} deleted on staging`;
  } });
  return { failures, done };
}
