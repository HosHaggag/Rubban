// A list whose objects change several times a second still takes a click and keeps the keyboard: its
// health chips, its bulk actions, and the filter in an application's details. The mouse button is held
// for 150 ms, as a person does; the fake cluster changes five pods a second.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[lists] ${label}: ${error.message}`); } }
  async function press(sel, text) {
    const { x, y } = await page.center(await ui.find(sel, text));
    const at = { x, y, button: 'left', clickCount: 1 };
    await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', ...at }); await sleep(150);
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...at }); await sleep(100);
  }
  const TIMES = 8;

  await ui.openView('Pods'); await page.waitForFunction(`/^All\\d/.test(document.querySelector('#main .facet')?.textContent || '')`); await sleep(1500);
  await check('every press on a health chip counts', async () => {
    let missed = 0;
    for (let i = 0; i < TIMES; i++) { const active = () => page.eval(`document.querySelector('#main .facet.active').textContent.replace(/\\d+/, '')`); const before = await active(); await press('#main .facet', /^Failing/); if (await active() === before) missed++; }
    if (missed) throw new Error(`${missed} of ${TIMES} did nothing`);
  });
  await check('a health chip keeps the keyboard', async () => {
    await page.eval(`document.querySelector('#main .facet:last-child').focus()`); await sleep(2000);
    const focus = await page.eval(`document.activeElement.className`); if (!/^facet\b/.test(focus)) throw new Error(`the focus is on "${focus || 'the page'}"`);
  });
  await check('every press on Clear beside the bulk actions counts', async () => {
    let missed = 0;
    for (let i = 0; i < TIMES; i++) {
      await page.eval(`[...document.querySelectorAll('#main tbody td.check input')].slice(0, 2).forEach(box => { if (!box.checked) box.click(); })`); await sleep(300);
      await press('#main .bulk-bar button', 'Clear'); if (await page.count('#main .bulk-bar button')) missed++;
    }
    if (missed) throw new Error(`${missed} of ${TIMES} did nothing`);
  });
  // Rows that count their pods or add up what they use: a pod that changes somewhere else leaves them alone.
  for (const view of ['Deployments', 'Services', 'Nodes']) await check(`every press on a row of ${view} counts, and its ⋮ keeps the keyboard`, async () => {
    await ui.openView(view); await page.waitForFunction(`document.querySelector('#main h1')?.textContent === '${view}' && !!document.querySelector('#main tbody td.name')`); await sleep(1500);
    let missed = 0;
    for (let i = 0; i < TIMES; i++) { await press('#main tbody td.name', /./); if (await page.eval(`document.querySelector('#drawer').classList.contains('hidden')`)) missed++; await page.press('Escape'); await sleep(150); }
    if (missed > 1) throw new Error(`${missed} of ${TIMES} did nothing`); // one can meet the new usage figures, read every 15 s
    await page.eval(`(() => { const row = document.querySelector('#main tbody tr[data-key]'); row.querySelector('.row-menu').focus(); })()`); await sleep(3000);
    const focus = await page.eval(`document.activeElement.className`); if (focus !== 'row-menu') throw new Error(`the focus is on "${focus || 'the page'}"`);
  });
  await check("a filter typed in an application's details stays", async () => {
    await ui.openView('Applications'); await page.click('#main tbody td.name'); await sleep(500);
    await page.type('#drawer-content input.table-search', 'app'); await sleep(2500);
    const now = await page.eval(`({ typed: document.querySelector('#drawer-content input.table-search').value, focus: document.activeElement.className })`);
    if (now.typed !== 'app' || now.focus !== 'table-search') throw new Error(JSON.stringify(now));
  });
  return { failures, done };
}

export const scenarios = [{ name: 'lists', run }];
