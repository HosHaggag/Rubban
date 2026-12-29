// An identity that may read some kinds and not others: every page says what it could not read, shows
// the rest, and leads to the list of permissions.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';

async function run(page, { apiUrl }) {
  const failures = []; const done = [];
  const ui = drive(page);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[permissions] ${label}: ${error.message}`); } }
  async function expect(what, read, ok, options) { const seen = await ui.until(read, ok, options); if (!ok(seen)) throw new Error(`${what}: ${JSON.stringify(seen)}`); }
  const fault = async query => { const res = await fetch(`${apiUrl}/_fakeapi/faults?${query}`, { method: 'POST' }); if (!res.ok) throw new Error(`fault ${query}: HTTP ${res.status}`); };
  const refuse = resource => fault(`status=403&resource=${resource}&for=300s`);
  const allow = () => fault('clear=1');

  await check('Check my access on a page that is refused shows the list of permissions', async () => {
    await refuse('ingresses');
    await ui.openView('Ingresses');
    await ui.click('#main .error-state button', 'Check my access');
    await expect('the access list', () => page.eval(`(() => { const main = document.querySelector('#main').getBoundingClientRect(); const panel = document.querySelector('#settings-access')?.getBoundingClientRect(); return panel ? { top: panel.top - main.top, room: main.height } : null; })()`), at => at && at.top > -5 && at.top < at.room / 2);
  });
  await allow().catch(() => {});
  await sleep(300);
  return { failures, done };
}

export const scenarios = [{ name: 'permissions', run }];
