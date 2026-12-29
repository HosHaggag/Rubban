// The Timeline is the tab in front when Rubban starts: it is drawn before the cluster's CRDs are
// known, and must still show the Argo CD syncs, without Refresh.
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  const argo = () => page.eval(`document.querySelector('#main h1')?.textContent === 'Timeline' ? [...document.querySelectorAll('.tl-entry')].filter(row => /Argo CD (synced|deployed|sync of)/.test(row.textContent)).length : 0`);
  await ui.openView('Timeline');
  await ui.click('.tl-range', '7d');
  const before = await ui.until(argo, Boolean, { timeout: 20000 });
  if (!before) return { failures: ['[timeline-start] no Argo CD entry on the Timeline of a cluster that has them'], done };
  await page.send('Page.reload');
  await page.waitForFunction(`document.querySelector('#main h1')?.textContent === 'Timeline'`, { timeout: 30000 });
  const after = await ui.until(argo, count => count === before, { timeout: 15000 });
  const notes = await page.eval(`document.querySelector('.tl-notes')?.textContent || ''`);
  if (after === before && !notes) done.push(`${after} Argo CD entries after a start on the Timeline`);
  else failures.push(`[timeline-start] ${after} of ${before} Argo CD entries after a start on the Timeline; its notes say "${notes}"`);
  return { failures, done };
}

export const scenarios = [{ name: 'timeline-start', run }];
