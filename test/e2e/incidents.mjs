// Every scenario of the fake API server's incidents namespace (fakeapi -print-incidents, which is
// livetest.Incidents) shows on Problems with its expected title, and when it should, its Diagnosis
// card renders with a title carrying the expected word and a next step (a hint or an action).
// Scenarios that have a Diagnosis but no Problems row are opened from their list instead.
import { execFileSync } from 'node:child_process';
import { sleep } from './cdp.mjs';

const LIST_VIEW = { pods: 'Pods', deployments: 'Deployments', jobs: 'Jobs', cronjobs: 'Cron Jobs', services: 'Services', ingresses: 'Ingresses',
  persistentvolumeclaims: 'Persistent Volume Claims', horizontalpodautoscalers: 'Horizontal Pod Autoscalers', secrets: 'Secrets', nodes: 'Nodes' };

// Marks an element and clicks it. A live update can draw the row again between the two, which takes the
// mark away: then it is marked again.
async function clickMarked(page, mark, selector) {
  for (let i = 0; ; i++) {
    if (!await mark()) return false;
    try { await page.click(selector); return true; } catch (error) { if (i === 4) throw error; }
  }
}

export async function smokeIncidents(page, { theme, fakeBin, shot } = {}) {
  const incidents = JSON.parse(execFileSync(fakeBin, ['-print-incidents'], { encoding: 'utf8' }));
  const failures = []; const checked = []; const uncovered = []; let logStepChecked = false;
  await page.click('.rail-button[data-section="problems"]'); await sleep(2500);
  // The smallest element holding the name and an Open button is the row.
  // With a title, prefer the row that also carries it (a Deployment and its pods can both have rows).
  const rowOf = (name, title = '') => `(() => { const re = new RegExp('(^|\\\\s)' + ${JSON.stringify(name)} + '(\\\\s|$)'); const all = [...document.querySelectorAll('#main *')].filter(e => e.children.length > 2 && re.test(e.innerText || '') && [...e.querySelectorAll('button')].some(b => b.innerText.trim() === 'Open')); const titled = all.filter(e => e.innerText.includes(${JSON.stringify(title)})); const rows = titled.length ? titled : all; rows.sort((a, b) => a.innerText.length - b.innerText.length); return rows[0] || null; })()`;
  for (const inc of incidents) {
    if (!inc.problem && !inc.diagnose) { uncovered.push(inc.name); continue; }
    checked.push(inc.name);
    const fail = text => failures.push(`[${theme}] incident ${inc.name}: ${text}`);
    page.clearProblems();
    if (inc.problem) {
      const row = await page.eval(`(${rowOf(inc.name, inc.problem)} || {}).innerText || ''`);
      if (!row) { fail('no row on Problems'); continue; }
      if (!row.includes(inc.problem)) fail(`the Problems row does not say "${inc.problem}": ${row.replace(/\s+/g, ' ').slice(0, 120)}`);
      if (!inc.diagnose) continue;
      const mark = () => page.eval(`(() => { const b = [...(${rowOf(inc.name, inc.problem)}?.querySelectorAll('button') || [])].find(b => b.innerText.trim() === 'Open'); b?.setAttribute('data-e2e', 'open'); return Boolean(b); })()`);
      if (!await clickMarked(page, mark, '[data-e2e=open]')) { fail('its Problems row has no Open button'); continue; }
      await page.eval(`document.querySelector('[data-e2e=open]')?.removeAttribute('data-e2e')`);
    } else {
      // No Problems row expected: open it from its list.
      await page.press('Control+k'); await page.waitFor('#command-search');
      await page.type('#command-search', LIST_VIEW[inc.resource] || inc.resource); await sleep(300); await page.press('Enter'); await sleep(1500);
      await page.type('#main input.table-search', inc.name, { clear: true }); await sleep(700);
      const mark = () => page.eval(`(() => { const tr = [...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.split(/\\s+/).includes(${JSON.stringify(inc.name)})); if (!tr) return false; tr.setAttribute('data-e2e', 'row'); return true; })()`);
      if (!await clickMarked(page, mark, '[data-e2e=row]')) { fail(`not in the ${LIST_VIEW[inc.resource]} list`); await page.click('.rail-button[data-section="problems"]'); await sleep(1500); continue; }
    }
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
    // Once: the Diagnosis' log step opens the dock and closes the details, which would cover half of it.
    if (card && !logStepChecked && await page.eval(`(() => { const b = [...document.querySelectorAll('#drawer .diagnosis-actions button')].find(b => b.innerText.trim() === 'Logs of the crashed run'); b?.setAttribute('data-e2e', 'logs'); return Boolean(b); })()`)) {
      logStepChecked = true;
      await page.click('[data-e2e=logs]'); await sleep(300);
      const after = await page.eval(`({ drawer: !document.querySelector('#drawer').classList.contains('hidden'), dock: !document.querySelector('#dock').classList.contains('hidden'), focus: Boolean(document.activeElement?.closest('#dock')) })`);
      if (after.drawer) fail('Logs of the crashed run left the details open over the log dock');
      if (!after.dock) fail('Logs of the crashed run did not open the log dock');
      if (!after.focus) fail('Logs of the crashed run did not move focus to the log dock');
      await page.click('#dock-close'); await sleep(200);
      await page.eval(`document.querySelector('[data-e2e=logs]')?.removeAttribute('data-e2e')`);
    }
    await page.press('Escape'); await sleep(250);
    if (!inc.problem) { await page.click('.rail-button[data-section="problems"]'); await sleep(1500); }
  }
  if (!logStepChecked) failures.push(`[${theme}] no incident's Diagnosis offered Logs of the crashed run`);
  return { checked, uncovered, failures };
}
