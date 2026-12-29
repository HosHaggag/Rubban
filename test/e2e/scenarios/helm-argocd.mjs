// Helm and Argo CD forms with two clusters, checked at request level (the fake servers run with
// -gitops): a bulk Hard refresh of Argo CD applications stays on staging when the prod tab comes to
// the front half way, a Sync and a Roll back carry the sync options the application declares, and the
// Upgrade dialog of one release never holds the values of another, and emptied it clears the release's.
import { sleep } from '../cdp.mjs';
import { menus } from './menus.mjs';

async function run(page, { url, token, apiUrls }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[helm-argocd] ${text}`);
  const requests = async (cluster, after) => (await (await fetch(`${apiUrls[cluster]}/_fakeapi/requests?after=${after}`)).json());
  const fault = query => fetch(`${apiUrls.staging}/_fakeapi/faults?${query}`, { method: 'POST' });
  const helm = async body => {
    const res = await fetch(`${url}api/helm`, { method: 'POST', headers: { 'X-Rubban-Token': token, 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    return { ok: res.ok, text: await res.text() };
  };
  const go = async (js, what) => {
    if (!await page.eval(`(() => { const e = ${js}; if (!e) return false; e.click(); return true; })()`)) throw new Error(`no ${what}`);
  };
  const nav = async label => {
    for (let i = 0; i < 60 && await page.count('#navigation .nav-group[aria-expanded="false"]'); i++) { await page.click('#navigation .nav-group[aria-expanded="false"]'); await sleep(50); }
    await go(`[...document.querySelectorAll('#navigation .nav-item:not(.nav-group)')].find(e => e.innerText.trim() === ${JSON.stringify(label)})`, `sidebar item ${label}`);
    await page.waitForFunction(`document.querySelectorAll('#main tbody tr').length > 1`, { timeout: 15000 });
    await sleep(500);
  };
  const front = async name => { await go(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => t.innerText.trim().startsWith(${JSON.stringify(name)}))`, `${name} tab`); };
  const upgrade = async name => {
    await go(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes(${JSON.stringify(name)}))?.querySelector('button.row-menu')`, `row menu of ${name}`); await sleep(150);
    await go(`[...document.querySelectorAll('.menu-item')].find(e => /Upgrade$/.test(e.innerText.trim()))`, 'Upgrade in the menu'); await sleep(200);
  };
  const box = name => page.eval(`document.querySelector('#action-dialog[open] [name=${name}]')?.value`);
  async function check(label, act) {
    try { await act(); done.push(label); } catch (error) { fail(`${label}: ${error.message}`); }
    await fault('clear=1');
    for (let i = 0; i < 3; i++) { await page.press('Escape'); await sleep(150); }
  }

  // A prod tab and a staging tab, staging in front.
  await go(`[...document.querySelectorAll('.context-choice')].find(c => /^\\s*prod\\b/.test(c.innerText))`, 'prod in the cluster choices'); await sleep(2500);
  await page.press('Control+t'); await sleep(500); await page.type('#switcher-search', 'staging'); await sleep(300); await page.press('Enter'); await sleep(3000);

  await check('Argo CD: a bulk Hard refresh stays on staging when prod comes to the front', async () => {
    await nav('Manage');
    const marks = { prod: (await requests('prod', 999999999)).next, staging: (await requests('staging', 999999999)).next };
    const selected = await page.eval(`document.querySelectorAll('#main table')[0].querySelectorAll('tbody tr').length`);
    await go(`document.querySelector('#main thead input[type=checkbox]')`, 'select-all box'); await sleep(300);
    await go(`[...document.querySelectorAll('.bulk-bar button')].find(b => b.innerText.trim() === 'Hard refresh')`, 'Hard refresh in the bulk bar');
    await front('prod');
    const refreshed = async cluster => (await requests(cluster, marks[cluster])).items.filter(r => r.method === 'PATCH' && r.path.includes('/applications/')).length;
    for (let i = 0; i < 40 && await refreshed('staging') + await refreshed('prod') < selected; i++) await sleep(250);
    const [staging, prod] = [await refreshed('staging'), await refreshed('prod')];
    if (prod || staging !== selected) throw new Error(`${staging} of ${selected} applications refreshed on staging and ${prod} on prod`);
  });

  await check('Argo CD: Sync and Roll back carry the sync options the application declares', async () => {
    const path = `${apiUrls.staging}/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/storefront`;
    const syncPolicy = { syncOptions: ['ServerSideApply=true', 'RespectIgnoreDifferences=true', 'SkipDryRunOnMissingResource=true'], retry: { limit: 3, backoff: { duration: '10s', factor: 3, maxDuration: '10m' } } };
    await fetch(path, { method: 'PATCH', headers: { 'Content-Type': 'application/merge-patch+json' }, body: JSON.stringify({ spec: { syncPolicy } }) });
    // The fake's stand-in for the controller keeps the operation it ran in status.operationState.
    const ran = async before => {
      for (let i = 0; i < 40; i++) {
        const { operation, status } = await (await fetch(path)).json();
        if (!operation && status.operationState?.finishedAt && JSON.stringify(status.operationState.operation) !== before) return status.operationState.operation;
        await sleep(250);
      }
      throw new Error('no operation ran');
    };
    const before = JSON.stringify((await (await fetch(path)).json()).status.operationState.operation);
    await front('staging'); await sleep(1500); await nav('Manage'); await sleep(1500);
    await go(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes('storefront'))?.querySelector('button.row-menu')`, 'row menu of storefront'); await sleep(150);
    await go(`[...document.querySelectorAll('.menu-item')].find(e => /Sync…$/.test(e.innerText.trim()))`, 'Sync… in the menu'); await sleep(300);
    const ticked = await page.eval(`[...document.querySelectorAll('#action-dialog[open] .check-grid input:checked')].map(i => i.name).join(' ')`);
    if (ticked !== 'respectIgnoreDifferences serverSideApply') throw new Error(`the dialog opened with "${ticked}" ticked`);
    if (!/SkipDryRunOnMissingResource=true/.test(await page.eval(`document.querySelector('#action-dialog[open]').innerText`))) throw new Error('the dialog does not name the option it has no box for');
    await go(`document.querySelector('#action-dialog[open] button[type=submit]')`, 'Synchronize');
    const sync = await ran(before);
    if (sync.sync.syncOptions?.length !== 3 || sync.retry?.limit !== 3 || sync.retry.backoff?.duration !== '10s') throw new Error(`Sync wrote ${JSON.stringify(sync)}`);
    await page.eval(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes('storefront'))?.click()`);
    await page.waitForFunction(`[...document.querySelectorAll('#drawer button')].some(b => b.textContent.trim() === 'Roll back')`, { timeout: 8000 });
    await go(`[...document.querySelectorAll('#drawer button')].find(b => b.textContent.trim() === 'Roll back')`, 'Roll back in the history');
    const back = await ran(JSON.stringify(sync));
    if (back.sync.syncOptions?.length !== 3 || !back.sync.syncStrategy?.apply) throw new Error(`Roll back wrote ${JSON.stringify(back)}`);
  });

  // One Argo CD for several clusters: a Deployment of the same name in Argo CD's own cluster is another one.
  await check('Argo CD: the resources of an application that deploys to another cluster cannot be acted on here', async () => {
    const { rightClick, expect } = menus(page); const base = `${apiUrls.staging}/apis`;
    const send = (method, path, body) => fetch(base + path, { method, headers: { 'Content-Type': method === 'PATCH' ? 'application/merge-patch+json' : 'application/json' }, body: JSON.stringify(body) });
    const deployment = '/apps/v1/namespaces/ns-01/deployments'; const labels = { app: 'storefront' };
    await send('POST', deployment, { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'storefront', namespace: 'ns-01' }, spec: { replicas: 1, selector: { matchLabels: labels }, template: { metadata: { labels }, spec: { containers: [{ name: 'web', image: 'nginx' }] } } } });
    const application = '/argoproj.io/v1alpha1/namespaces/argocd/applications/storefront';
    const row = '#drawer .table-panel tbody td.name';
    const open = async () => {
      await page.press('Escape'); await nav('Manage'); await go(`[...document.querySelectorAll('#main td.name')].find(td => td.textContent === 'storefront')`, 'storefront in the list');
      await page.waitFor(row);
      return rightClick(row, 'storefront');
    };
    expect(await open(), ['Open details', 'Restart', 'Delete']); await page.press('Escape');
    await send('PATCH', application, { spec: { destination: { server: 'https://prod.example.com:6443' } } });
    await sleep(1500);
    const menu = await open();
    if (menu.labels.join() !== 'Copy name,Copy namespace/name') throw new Error(`the menu offers ${menu.labels.join(', ')}`);
    if (!/in prod\.example\.com:6443$/.test(menu.heads[0])) throw new Error(`the menu is headed "${menu.heads[0]}"`);
    await page.press('Escape');
    const mark = (await requests('staging', 999999999)).next;
    await page.click(row); await sleep(800);
    const asked = (await requests('staging', mark)).items.filter(r => r.path.includes('/deployments/storefront'));
    if (asked.length || !/^application/i.test(await page.text('#drawer-kind'))) throw new Error('a click opened the object of the same name in this cluster');
    await send('PATCH', application, { spec: { destination: { server: 'https://kubernetes.default.svc' } } });
    await fetch(`${base}${deployment}/storefront`, { method: 'DELETE' });
  });

  const repo = await helm({ action: 'repo-add', repo: 'fake', url: `${apiUrls.staging}/_fakeapi/charts/` });
  if (!repo.ok) { done.push(`Helm checks skipped, is helm on the PATH? (${repo.text.slice(0, 160)})`); return { failures, done }; }
  // Two releases with values of their own.
  for (const [name, version] of [['ingress-nginx', '4.12.0'], ['payments-api', '2.4.0']]) {
    const answer = await helm({ action: 'upgrade', context: 'staging', namespace: 'platform', name, chart: `fake/${name}`, version, values: `owner: ${name}\n` });
    if (!answer.ok) { fail(`could not prepare the release ${name}: ${answer.text.slice(0, 200)}`); return { failures, done }; }
  }
  await front('staging'); await sleep(1500);

  await check('Helm: the Upgrade dialog of a release never holds the values of the one opened before', async () => {
    await nav('Releases');
    await fault('slow=1500ms&for=60s');
    await upgrade('ingress-nginx'); await page.press('Escape'); await sleep(200);
    await upgrade('payments-api');
    if (await box('name') !== 'payments-api') throw new Error(`the dialog of ${await box('name')} is open instead`);
    for (let i = 0; i < 100 && !await box('values'); i++) await sleep(150);
    const values = await box('values');
    if (values !== 'owner: payments-api\n') throw new Error(`the Values box holds ${JSON.stringify(values)}`);
  });

  await check('Helm: Upgrade with the Values box emptied goes back to the chart’s defaults', async () => {
    const own = async () => (await (await fetch(`${url}api/helm/release?context=staging&namespace=platform&name=ingress-nginx`, { headers: { 'X-Rubban-Token': token } })).json()).values;
    if (!/owner: ingress-nginx/.test(await own())) throw new Error(`the release has the values ${JSON.stringify(await own())} to begin with`);
    await upgrade('ingress-nginx');
    await page.waitForFunction(`/owner/.test(document.querySelector('#action-dialog[open] textarea')?.value) && document.querySelector('#action-dialog[open] [name=chart]').value !== ''`, { timeout: 15000 });
    await page.type('#action-dialog[open] textarea', '', { clear: true });
    await go(`document.querySelector('#action-dialog[open] button[type=submit]')`, 'Upgrade');
    await page.waitForFunction(`/Completed|Failed/.test(document.querySelector('#action-dialog .form-status')?.innerText || '') || !document.querySelector('#action-dialog[open]')`, { timeout: 60000 });
    if (!/^(null|\{\})\s*$/.test(await own())) throw new Error(`the release still has the values ${JSON.stringify(await own())}`);
  });
  return { failures, done };
}

export const scenarios = [{ name: 'helm-argocd', clusters: 2, run }];
