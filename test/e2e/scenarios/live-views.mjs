// Live data arrives while somebody reads, selects, clicks and types: what they are in the middle of
// stays. The fake cluster changes five pods a second, so each of these views is drawn again meanwhile.
// Timeline, Capacity and Metrics.
import { sleep } from '../cdp.mjs';
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  const check = (label, ok, got) => { if (ok) done.push(label); else failures.push(`[live-views] ${label}: ${got}`); };

  // ---- Timeline: a row, the text selected in it and a click that takes longer than a redraw ----
  await ui.openView('Timeline');
  await page.waitFor('.tl-entry', { timeout: 30000 });
  await sleep(3000);
  await page.eval(`(() => { const row = document.querySelectorAll('.tl-entry')[2]; row.dataset.e2e = 'kept'; const range = document.createRange(); range.selectNodeContents(row.querySelector('.tl-title')); getSelection().removeAllRanges(); getSelection().addRange(range); })()`);
  await sleep(4000);
  const kept = await page.eval(`({ rows: document.querySelectorAll('[data-e2e="kept"]').length, selected: getSelection().toString() })`);
  check('Timeline: a row and the text selected in it stay', kept.rows === 1 && kept.selected, JSON.stringify(kept));
  const at = await page.eval(`(() => { getSelection().removeAllRanges(); const row = document.querySelectorAll('.tl-entry')[2]; const box = row.querySelector('.tl-title').getBoundingClientRect(); return { x: box.left + 10, y: box.top + box.height / 2, id: row.id, open: row.classList.contains('open') }; })()`);
  await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: at.x, y: at.y });
  await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: at.x, y: at.y, button: 'left', clickCount: 1 });
  await sleep(1500);
  await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: at.x, y: at.y, button: 'left', clickCount: 1 });
  const opened = await ui.until(() => page.eval(`document.getElementById(${JSON.stringify(at.id)})?.classList.contains('open')`), Boolean, { timeout: 1000 });
  check('Timeline: a slow click opens its row', opened && !at.open, 'the row did not open');
  await sleep(2500);
  check('Timeline: the opened row stays open, with the keyboard in it', await page.eval(`document.activeElement?.id === ${JSON.stringify(at.id)} && !!document.querySelector('.tl-detail')`), await page.eval(`document.activeElement?.outerHTML.slice(0, 120)`));

  // ---- Capacity: a filter typed in the drain simulator, and its opened explanation ----
  await ui.openView('Capacity');
  await page.waitFor('.cap-node', { timeout: 30000 });
  await page.eval(`document.querySelector('.cap-node input[type=checkbox]').click()`);
  await ui.click('.cap-sim button', /^Simulate drain/);
  const simulator = '.cap-sim input[placeholder="Filter pods…"]';
  await page.type(simulator, 'app-1', { clear: true });
  await page.eval(`[...document.querySelectorAll('.cap-sim details')].at(-1).open = true`);
  await sleep(4000);
  const sim = await page.eval(`(() => { const input = document.querySelector('${simulator}'); return { filter: input?.value, focused: !!input && document.activeElement === input, open: [...document.querySelectorAll('.cap-sim details')].at(-1)?.open }; })()`);
  check('Capacity: the simulator keeps its filter, the focus and the opened explanation', sim.filter === 'app-1' && sim.focused && sim.open, JSON.stringify(sim));

  // ---- Metrics: a filter typed over the live samples, with the next samples arriving ----
  await ui.openView('Metrics & monitoring');
  const samples = 'input[placeholder="Filter samples…"]';
  await page.type(samples, 'app-11', { clear: true });
  await page.eval(`import('/kit.js').then(({ hooks }) => hooks.usage.refresh())`);
  await sleep(500);
  const typed = await page.eval(`(() => { const input = document.querySelector('${samples}'); return { filter: input.value, focused: document.activeElement === input, count: input.closest('.table-panel').querySelector('.table-count').textContent }; })()`);
  check('Metrics: the live samples keep their filter', typed.filter === 'app-11' && typed.focused && / of /.test(typed.count), JSON.stringify(typed));
  return { failures, done };
}

export const scenarios = [{ name: 'live-views', run }];
