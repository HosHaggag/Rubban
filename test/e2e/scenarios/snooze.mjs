// A snoozed problem is hidden, not forgotten: Problems and the Overview say how many there are, and it can
// be looked at and woken.
import { drive } from '../drive.mjs';

async function run(page) {
  const failures = []; const done = [];
  const ui = drive(page);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[snooze] ${label}: ${error.message}`); } }
  async function expect(what, read, ok, options) { const seen = await ui.until(read, ok, options); if (!ok(seen)) throw new Error(`${what}: ${JSON.stringify(seen)}`); }
  const list = () => page.eval(`document.querySelector('#main .problems-list').innerText.replace(/\\s+/g, ' ')`);
  const awake = () => page.eval(`[...document.querySelectorAll('#main .problem-row:not(.snoozed)')].map(row => row.dataset.key)`);
  const asleep = () => page.eval(`[...document.querySelectorAll('#main .problem-row.snoozed')].map(row => row.dataset.key)`);
  const tile = () => page.eval(`[...document.querySelectorAll('#main .cards .card')].at(-1).innerText.replace(/\\s+/g, ' ')`);
  const openProblems = async () => { await page.click('#problems-button'); await page.waitFor('#main .problems-list'); };

  await openProblems(); await page.waitFor('#main .problem-row', { timeout: 30000 });
  const [first] = await awake();
  await check('a snoozed problem is counted, and shown on request', async () => {
    await page.click('#main .problem-row .pa-snooze'); await expect('the summary', list, text => /1 snoozed · Show/i.test(text));
    if ((await awake()).includes(first)) throw new Error('it is still listed');
    await page.click('#main .problem-snoozed'); await expect('the snoozed rows', asleep, keys => keys.join() === first);
    await expect('its row', list, text => /Snoozed until \d/.test(text));
  });
  await check('Wake brings it back', async () => { await page.click('#main .problem-row.snoozed .pa-snooze'); await expect('the rows', awake, keys => keys.includes(first)); await expect('the snoozed rows', asleep, keys => !keys.length); });
  await check('with every problem snoozed nothing is called healthy', async () => {
    for (let i = 0; i < 40 && (await awake()).length; i++) await page.eval(`[...document.querySelectorAll('#main .problem-row:not(.snoozed) .pa-snooze')].forEach(node => node.click())`);
    await expect('the page', list, text => /^. Nothing else to report in 1 cluster/.test(text) && /\d+ snoozed · Hide/.test(text) && !/look healthy/.test(text));
  });
  await check("the Overview's Problems tile counts them", async () => { await ui.openView('Overview'); await expect('the tile', tile, text => /· \d+ snoozed/.test(text), { timeout: 15000 }); });
  await openProblems();
  await page.eval(`(async () => { for (let i = 0; i < 300; i++) { const wake = document.querySelector('#main .problem-row.snoozed .pa-snooze'); if (!wake) break; wake.click(); } })()`);
  await check('all of them can be woken', () => expect('the snoozed rows', asleep, keys => !keys.length));
  return { failures, done };
}

export const scenarios = [{ name: 'snooze', run }];
