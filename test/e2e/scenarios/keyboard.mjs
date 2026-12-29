// The / key the shortcut list, the tour and the sidebar itself name: it goes to the sidebar's filter from
// anywhere but a text field, also when the sidebar is folded away.
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  const look = () => page.eval(`({ focus: document.activeElement.id || document.activeElement.tagName, filter: document.querySelector('#nav-search').value, views: [...document.querySelectorAll('#navigation .nav-item:not(.nav-group)')].map(node => node.textContent), folded: document.querySelector('#app').classList.contains('sidebar-collapsed') })`);
  async function check(label, act, ok) {
    try { await act(); const seen = await ui.until(look, ok, { timeout: 3000 }); if (!ok(seen)) throw new Error(JSON.stringify(seen)); done.push(label); } catch (error) { failures.push(`[keyboard] ${label}: ${error.message}`); }
  }
  const leave = () => page.eval(`(() => { const filter = document.querySelector('#nav-search'); filter.value = ''; filter.dispatchEvent(new Event('input')); document.querySelector('#main').focus(); })()`);

  await ui.openView('Pods'); await page.focus('#main');
  await check('/ goes to the sidebar filter', () => page.press('/'), seen => seen.focus === 'nav-search' && seen.filter === '');
  await check('what is typed next filters the sidebar', () => page.type(null, 'secr'), seen => seen.filter === 'secr' && seen.views.join() === 'Secrets');
  await check('pressed again from the page, it selects the old filter to type over', async () => { await page.focus('#main'); await page.press('/'); await page.type(null, 'node'); }, seen => seen.filter === 'node' && seen.views.includes('Nodes'));
  await leave();
  await check('in a text field it is a slash', async () => { await page.focus('#main input.table-search'); await page.press('/'); }, seen => seen.focus !== 'nav-search' && seen.filter === '');
  await check('it unfolds a sidebar that is folded away', async () => { await page.focus('#main'); await page.press('Control+b'); await ui.until(look, seen => seen.folded); await page.press('/'); }, seen => !seen.folded && seen.focus === 'nav-search');
  await leave();
  await check('it does nothing behind a dialog', async () => { await page.press('?'); await page.waitFor('#action-dialog[open]'); await page.press('/'); }, seen => seen.focus !== 'nav-search');
  await page.press('Escape');
  return { failures, done };
}

export const scenarios = [{ name: 'keyboard', run }];
