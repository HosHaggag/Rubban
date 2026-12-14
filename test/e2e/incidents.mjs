// Every scenario of the fake API server's incidents namespace (fakeapi -print-incidents, which is
// livetest.Incidents) shows on Problems with its expected title, and when it should, its Diagnosis
// card renders with a title carrying the expected word and a next step (a hint or an action).
import { execFileSync } from 'node:child_process';
import { sleep } from './cdp.mjs';

export async function smokeIncidents(page, { theme, fakeBin, shot } = {}) {
  const incidents = JSON.parse(execFileSync(fakeBin, ['-print-incidents'], { encoding: 'utf8' }));
  const failures = []; const checked = []; const uncovered = [];
  await page.click('.rail-button[data-section="problems"]'); await sleep(2500);
  // The smallest element holding the name and an Open button is the row.
  const rowOf = name => `(() => { const re = new RegExp('(^|\\\\s)' + ${JSON.stringify(name)} + '(\\\\s|$)'); const rows = [...document.querySelectorAll('#main *')].filter(e => e.children.length > 2 && re.test(e.innerText || '') && [...e.querySelectorAll('button')].some(b => b.innerText.trim() === 'Open')); rows.sort((a, b) => a.innerText.length - b.innerText.length); return rows[0] || null; })()`;
  for (const inc of incidents) {
    if (!inc.problem && !inc.diagnose) { uncovered.push(inc.name); continue; }
    checked.push(inc.name);
    const fail = text => failures.push(`[${theme}] incident ${inc.name}: ${text}`);
    const row = await page.eval(`(${rowOf(inc.name)} || {}).innerText || ''`);
    if (!row) { fail('no row on Problems'); continue; }
    if (inc.problem && !row.includes(inc.problem)) fail(`the Problems row does not say "${inc.problem}": ${row.replace(/\s+/g, ' ').slice(0, 120)}`);
    if (!inc.diagnose) continue;
    page.clearProblems();
    await page.eval(`[...${rowOf(inc.name)}.querySelectorAll('button')].find(b => b.innerText.trim() === 'Open').setAttribute('data-e2e', 'open')`);
    await page.click('[data-e2e=open]');
    await page.eval(`document.querySelector('[data-e2e=open]')?.removeAttribute('data-e2e')`);
    let card = null;
    for (let i = 0; i < 40 && !card; i++) {
      await sleep(150);
      card = await page.eval(`(() => { const c = document.querySelector('#drawer:not(.hidden) .diagnosis'); if (!c) return null; return { title: (c.querySelector('.diagnosis-title') || {}).innerText || '', hints: c.querySelectorAll('.diagnosis-hints li').length, actions: c.querySelectorAll('.diagnosis-actions button').length }; })()`);
    }
    if (!card) fail('no Diagnosis in its details');
    else {
      if (inc.expect && !card.title.toLowerCase().includes(inc.expect.toLowerCase())) fail(`Diagnosis "${card.title}" does not say "${inc.expect}"`);
      if (!card.hints && !card.actions) fail('Diagnosis without a next step');
    }
    for (const e of page.problems().exceptions) fail('exception: ' + e.text.split('\n')[0]);
    if (shot) await shot('incident ' + inc.name).catch(() => {});
    await page.press('Escape'); await sleep(250);
  }
  return { checked, uncovered, failures };
}
