// The Pods view at 10,000 pods on a slow API server (every list page after the first 100 ms late):
// the first rows are drawn while the rest of the list arrives, the count says it is still loading,
// health counts and select-all wait, and a filter typed meanwhile shows every matching row once the
// whole list is there.
import { sleep } from './cdp.mjs';

export async function smokeFirstLoad(page) {
  const failures = [];
  await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'Pods'); await sleep(300);
  // Watch the table from the moment the view opens: when the first row and the final count appear,
  // and what the toolbar says in between.
  await page.eval(`(() => {
    const t = window.__firstLoad = { start: performance.now(), loading: [] };
    new MutationObserver(() => {
      const main = document.querySelector('#main'); if (main?.querySelector('h1')?.textContent !== 'Pods') return; // the Overview, in front for a moment longer, has tables too
      const count = main.querySelector('.table-count')?.innerText || '';
      const now = performance.now();
      if (!t.firstRow && main.querySelector('tbody tr[data-key]')) t.firstRow = now;
      if (/^Loading|of about [0-9,]+…$/.test(count)) {
        if (t.loading.length < 50) t.loading.push({ count, head: main.querySelector('input[aria-label="Select all rows"]')?.disabled ?? null, chip: main.querySelector('.facet b')?.innerText ?? null });
        if (!t.filtered) { t.filtered = true; const box = main.querySelector('.table-search'); box.value = 'ns-03'; box.dispatchEvent(new Event('input')); }
      }
      if (/items$/.test(count) && !t.synced) { t.synced = now; t.finalCount = count; }
    }).observe(document.body, { subtree: true, childList: true, characterData: true });
  })()`);
  await page.press('Enter');
  let t = null;
  for (let i = 0; i < 300 && !t?.synced; i++) { await sleep(100); t = await page.eval('window.__firstLoad'); }
  if (!t?.synced) return { failures: ['first load: the Pods view never finished loading 10,000 pods'], timings: t };
  const firstRow = Math.round(t.firstRow - t.start); const synced = Math.round(t.synced - t.start);
  if (!t.firstRow || firstRow > synced - 1000) failures.push(`first load: first row at ${firstRow} ms, complete at ${synced} ms (the first rows should come well before the rest)`);
  if (!t.loading.some(s => /^(?:Loading )?[\d,]+ of about 10,000…$/.test(s.count))) failures.push(`first load: no "… of about 10,000…" while loading (saw ${JSON.stringify(t.loading.slice(0, 3))})`);
  if (t.loading.some(s => s.head === false)) failures.push('first load: select-all was enabled before the list was complete');
  if (t.loading.some(s => s.chip !== null && s.chip !== '…')) failures.push('first load: a health count was shown before the list was complete');
  // The filter typed while loading, against the same filter typed now on the complete list.
  const again = await page.eval(`(() => { const box = document.querySelector('#main .table-search'); box.value = ''; box.dispatchEvent(new Event('input')); const all = document.querySelector('#main .table-count').innerText; box.value = 'ns-03'; box.dispatchEvent(new Event('input')); return { all, filtered: document.querySelector('#main .table-count').innerText }; })()`);
  if (again.filtered !== t.finalCount) failures.push(`first load: the filter typed while loading shows "${t.finalCount}", typed again "${again.filtered}"`);
  if (again.all !== '10,000 items') failures.push(`first load: the complete list says "${again.all}"`);
  for (const problem of page.problems().exceptions) failures.push(`first load: exception ${problem.text.split('\n')[0]}`);
  return { failures, timings: { firstRow, synced } };
}
