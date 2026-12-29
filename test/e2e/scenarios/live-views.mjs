// Live data arrives while somebody reads, selects, clicks and types: what they are in the middle of
// stays. The fake cluster changes five pods a second, so each of these views is drawn again meanwhile.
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
  return { failures, done };
}

export const scenarios = [{ name: 'live-views', run }];
