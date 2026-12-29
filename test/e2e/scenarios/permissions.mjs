// An identity that may read some kinds and not others: every page says what it could not read, shows
// the rest, and leads to the list of permissions.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';

async function run(page, { apiUrl }) {
  const failures = []; const done = [];
  const ui = drive(page);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[permissions] ${label}: ${error.message}`); } }
  async function expect(what, read, ok, options) { const seen = await ui.until(read, ok, options); if (!ok(seen)) throw new Error(`${what}: ${JSON.stringify(seen)?.slice(0, 900)}`); }
  const fault = async query => { const res = await fetch(`${apiUrl}/_fakeapi/faults?${query}`, { method: 'POST' }); if (!res.ok) throw new Error(`fault ${query}: HTTP ${res.status}`); };
  const refuse = resource => fault(`status=403&resource=${resource}&for=300s`);
  // Refused from the start: the page, and Rubban's server, keep the lists of a view opened before for a while.
  const again = async resource => { await refuse(resource); await fault('drop=1'); await page.eval(`delete document.documentElement.dataset.ready`); await page.send('Page.reload'); await sleep(500); await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 30000 }); };
  const allow = () => fault('clear=1');

  await check('Check my access on a page that is refused shows the list of permissions', async () => {
    await again('ingresses');
    await ui.openView('Ingresses');
    await ui.click('#main .error-state button', 'Check my access', { timeout: 20000 });
    await expect('the access list', () => page.eval(`(() => { const main = document.querySelector('#main').getBoundingClientRect(); const panel = document.querySelector('#settings-access')?.getBoundingClientRect(); return panel ? { top: panel.top - main.top, room: main.height } : null; })()`), at => at && at.top > -5 && at.top < at.room / 2);
  });
  await allow();

  // ---- One kind refused: nothing goes on loading, and nothing reads as empty that was not read ----
  const text = () => page.eval(`document.querySelector('#main').innerText.replace(/\\s+/g, ' ')`);
  const waiting = /Loading|Waiting for metrics|Measuring|Looking for usage/;
  const view = async (title, ...wanted) => { await ui.openView(title); await expect(`${title} says`, text, seen => !waiting.test(seen) && wanted.every(words => seen.includes(words)), { timeout: 20000 }); };

  await check('Overview without the events lists the other issues', async () => {
    await again('events');
    await view('Overview', 'Could not read events: you do not have permission for this.');
    const rows = await page.eval(`[...document.querySelectorAll('#main .table-panel')].at(-1).innerText`);
    if (/No issues:/.test(rows)) throw new Error(rows.slice(0, 200));
  });
  await allow();
  await check('Overview without the pods says what needs them', async () => { await again('pods'); await view('Overview', 'Needs the pod list, which could not be read', 'Cluster usage adds up what the pods request', 'Could not read pods: you do not have permission for this.'); });
  await check('Rightsizing without the pods has no cards left loading', () => view('Rightsizing', 'Needs the pod list, which could not be read'));
  await check('details whose pods are refused do not go on measuring', async () => {
    await ui.openView('Deployments'); await page.waitFor('#main tbody td.name'); await page.click('#main tbody td.name');
    await expect('the details say', () => page.eval(`document.querySelector('#drawer-content').innerText`), seen => seen.includes('Needs the pods, which could not be read.') && !waiting.test(seen), { timeout: 15000 });
    await page.press('Escape');
  });
  await allow();
  await check('Applications and Rightsizing without the Deployments say so', async () => {
    await again('deployments');
    await view('Applications', 'Could not read deployments: you do not have permission for this.');
    if (/No Deployments/.test(await text())) throw new Error('it says there are none');
    await view('Rightsizing', 'Could not read deployments: you do not have permission for this. The numbers here are without them.');
  });
  await allow().catch(() => {});
  await sleep(300);
  return { failures, done };
}

export const scenarios = [{ name: 'permissions', run }];
