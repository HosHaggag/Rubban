// The tabs come back after a restart as they were left, with the view opened last in front: also when it was
// opened from the sidebar or Ctrl+K, without a change of tab, cluster or namespace after it.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';

async function run(page, { url }) {
  const failures = []; const done = [];
  const ui = drive(page);
  const tabs = () => page.eval(`[...document.querySelectorAll('#tabbar .tab')].map(node => (node.classList.contains('active') ? '*' : '') + node.querySelector('.tab-title').textContent).join(', ')`);
  async function check(label, act, wanted) {
    try {
      await act(); const before = await ui.until(tabs, seen => seen === wanted);
      if (before !== wanted) throw new Error(`the tabs are ${before}, not ${wanted}`);
      await sleep(1000); await page.goto(url);
      const after = await ui.until(tabs, seen => seen === wanted); if (after !== wanted) throw new Error(`${wanted} came back as ${after}`);
      done.push(label);
    } catch (error) { failures.push(`[tabs] ${label}: ${error.message}`); }
  }
  await check('a view opened with Ctrl+K', () => ui.openView('Pods'), 'Overview, *Pods');
  await check('a view opened from the sidebar', () => ui.click('#navigation .nav-item', 'Nodes'), 'Overview, *Nodes');
  return { failures, done };
}

export const scenarios = [{ name: 'tabs', run }];
