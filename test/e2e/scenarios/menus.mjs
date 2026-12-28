// A menu belongs to the page it was opened on: when a key brings another tab, cluster or view to the
// front it closes, instead of staying open over a list it does not belong to (Restart in a menu opened
// on staging restarted staging's Deployment while the window showed production).
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  const front = () => page.eval(`document.querySelector('#context-switcher .context-name')?.textContent + ' / ' + document.querySelector('#main h1')?.textContent`);
  const menus = () => page.eval(`[...document.querySelectorAll('.popup-menu')].map(menu => menu.innerText.replace(/\\s+/g, ' ').trim()).join(' | ')`);
  const tab = async (title, cluster) => { await page.click(await ui.find('#tabbar .tab', new RegExp(`${cluster}.*${title}|${title}.*${cluster}`))); await inFront(`${cluster} / ${title}`); };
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
  const rowMenu = async () => { await page.type('#main input.table-search', 'app-1', { clear: true }); await page.click(await ui.find('#main tbody td.name', 'app-1'), { button: 'right' }); };
  const columnsMenu = () => page.click('#main .column-chooser');

  // Four tabs: Overview and Deployments on staging, then the same on prod.
  await ui.click('.context-choice strong', 'staging'); await inFront('staging / Cluster overview'); await ui.openView('Deployments');
  await page.press('Control+t'); await ui.click('#switcher-list .switcher-main strong', 'prod'); await inFront('prod / Cluster overview'); await ui.openView('Deployments');

  await check('a row menu, another view of the cluster', { from: ['Deployments', 'prod'], open: rowMenu, keys: 'Control+1', wanted: 'prod / Cluster overview' });
  await check('a row menu, the next tab on the other cluster', { from: ['Deployments', 'staging'], open: rowMenu, keys: 'Control+Tab', wanted: 'prod / Cluster overview' });
  await check('the Columns menu, its tab closed', { from: ['Deployments', 'staging'], open: columnsMenu, keys: 'Control+w', wanted: 'prod / Cluster overview' });
  return { failures, done };
}

export const scenarios = [{ name: 'menus', clusters: 2, run }];
