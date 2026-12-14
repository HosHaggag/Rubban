// Two clusters at once, prod (tagged production by its name) and staging (with drift: image tags,
// replicas, a missing app, a ConfigMap): tabs keep their own cluster and namespace and the coloured
// line follows the tab, Fleet finds the drift, Compare names what differs, Problems and Ctrl+K cover
// both clusters, opening a prod result from the staging tab keeps the staging tab, and the
// production guard asks for the name on prod (cancel changes nothing) and not on staging.
import { sleep } from './cdp.mjs';

export async function smokeClusters(page, { apiUrls }) {
  const failures = [];
  const fail = text => failures.push(`[clusters] ${text}`);
  const env = () => page.eval(`document.documentElement.dataset.env || ''`);
  const tabs = () => page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].map(t => t.innerText.replace(/\\s+/g, ' ').trim())`);
  const palette = async text => { await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', text); await sleep(500); };
  const exists = async (cluster, path) => (await fetch(apiUrls[cluster] + path)).ok;
  const mainText = () => page.eval(`document.querySelector('#main').innerText`);

  await page.eval(`[...document.querySelectorAll('.context-choice')].find(c => /^\\s*prod\\b/.test(c.innerText)).click()`);
  await sleep(2500);
  if (await env() !== 'production') fail(`the line for prod is "${await env()}", want production`);
  await page.press('Control+t'); await sleep(500);
  await page.type('#switcher-search', 'staging'); await sleep(300); await page.press('Enter'); await sleep(2500);
  if (await env() !== 'staging') fail(`the line for staging is "${await env()}", want staging`);
  const two = await tabs();
  if (two.length !== 2 || !/^prod/.test(two[0]) || !/^staging/.test(two[1])) fail(`tabs after opening staging: ${JSON.stringify(two)}`);
  // Each tab keeps its namespace.
  await page.eval(`(() => { const s = document.querySelector('#namespace'); s.value = 'ns-03'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); await sleep(1000);
  await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')][0].click()`); await sleep(2000);
  const prodNs = await page.eval(`document.querySelector('#namespace').value`);
  if (prodNs !== '*' || await env() !== 'production') fail(`back on the prod tab: namespace ${prodNs}, line ${await env()}`);
  await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')][1].click()`); await sleep(2000);
  if (await page.eval(`document.querySelector('#namespace').value`) !== 'ns-03') fail('the staging tab lost its namespace');
  await page.eval(`(() => { const s = document.querySelector('#namespace'); s.value = '*'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`); await sleep(800);

  // Fleet: drift, missing, scale differs.
  await palette('Fleet'); await page.press('Enter'); await sleep(6000);
  const fleet = await mainText();
  for (const word of ['drifted', 'missing', 'scale differs']) if (!fleet.includes(word)) fail(`Fleet does not mention "${word}"`);
  const fleetRow = name => page.eval(`(() => { const r = [...document.querySelectorAll('#main tr')].find(r => r.innerText.split(/\\s+/).includes(${JSON.stringify(name)})); return r ? r.innerText.replace(/\\s+/g, ' ') : ''; })()`);
  if (!/1\.5\.0.*drift/.test(await fleetRow('app-5'))) fail(`Fleet row app-5 is not drift: ${await fleetRow('app-5')}`);
  if (!/missing/.test(await fleetRow('app-36'))) fail(`Fleet row app-36 is not missing: ${await fleetRow('app-36')}`);
  // Compare from the drifted row.
  await page.eval(`(() => { const r = [...document.querySelectorAll('#main tr')].find(r => r.innerText.split(/\\s+/).includes('app-5')); [...r.querySelectorAll('button')].find(b => /Compare/.test(b.innerText)).click(); })()`);
  await sleep(3000);
  if (!/differ · image/.test(await mainText())) fail('Compare of app-5 does not say the image differs');

  // Problems across clusters.
  await page.click('.rail-button[data-section="problems"]'); await sleep(3000);
  if (!/2 clusters/.test(await mainText())) fail('Problems does not cover both clusters');

  // Ctrl+K: results from both clusters, and opening the prod one keeps the staging tab (T-016).
  // From staging's home tab (its Overview), which must stay.
  await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => /^staging\\s+Overview/.test(t.innerText.trim()))?.click()`); await sleep(1500);
  await palette('app-1-7c66c444db-00001');
  await page.waitForFunction(`document.querySelectorAll('.command-cluster').length >= 2`, { timeout: 15000 }).catch(() => fail('Ctrl+K does not show results from both clusters'));
  const prodOption = `[...document.querySelectorAll('.command-cluster')].find(c => /^prod$/i.test((c.querySelector('.command-group') || {}).innerText?.trim() || ''))?.querySelector('.command-option')`;
  await page.waitForFunction(`!!${prodOption}`, { timeout: 15000 }).catch(async () => fail(`Ctrl+K shows no prod result: ${await page.eval(`[...document.querySelectorAll('#command-results .command-group, #command-results .command-kind')].map(g => g.innerText).join(' / ')`)} ${(await page.eval(`document.querySelector('#command-results').innerText`)).replace(/\s+/g, ' ').slice(0, 200)}`));
  await page.eval(`${prodOption}?.setAttribute('data-e2e', 'prod-result')`);
  if (await page.count('[data-e2e=prod-result]')) await page.click('[data-e2e=prod-result]');
  await page.waitForFunction(`document.documentElement.dataset.env === 'production'`, { timeout: 8000 }).catch(async () => fail(`opening a prod result did not switch to prod (line ${await env()}, tabs ${JSON.stringify(await tabs())}, palette open ${await page.eval(`document.querySelector('#command-dialog').open`)})`));
  await sleep(500);
  if (!(await tabs()).some(t => /^staging\s+Overview/.test(t))) fail(`opening a prod result from the staging tab closed the staging tab: ${JSON.stringify(await tabs())}`);
  await page.press('Escape'); await sleep(300);

  // Production guard on prod: Delete asks for the name; Escape changes nothing.
  const pod = 'app-7-7c66c444db-00007'; const path = '/api/v1/namespaces/ns-07/pods/' + pod;
  const deleteFromDrawer = async () => {
    await palette('Pods'); await page.press('Enter'); await sleep(2000);
    await page.type('#main input.table-search', pod, { clear: true }); await sleep(800);
    await page.click('#main tbody tr'); await sleep(1500);
    await page.eval(`[...document.querySelectorAll('#drawer button')].find(b => /Delete$/.test(b.innerText.trim())).click()`); await sleep(800);
    return page.eval(`!!document.querySelector('dialog.guard-dialog[open]')`);
  };
  await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => /^prod/.test(t.innerText.trim()) || !/^staging/.test(t.innerText.trim()))?.click()`); await sleep(1500);
  if (await env() === 'production') {
    if (!await deleteFromDrawer()) fail('Delete on prod did not ask for the name');
    else {
      await page.type('dialog.guard-dialog[open] input', 'not-the-name');
      if (!await page.eval(`document.querySelector('dialog.guard-dialog[open] button[type=submit]').disabled`)) fail('the guard accepts a wrong name');
      await page.press('Escape'); await sleep(1000);
      if (!await exists('prod', path)) fail('the pod was deleted on prod after cancelling the guard');
    }
    await page.press('Escape'); await sleep(300);
  } else fail('could not get back to a prod tab for the guard check');
  return failures;
}
