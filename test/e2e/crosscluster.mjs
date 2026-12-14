// Request-level proof that actions started from cross-cluster surfaces reach the intended cluster
// and nothing else: with a tab of the OTHER cluster in front, each action runs on prod (or, in
// reverse, on staging), and each fake API server's request log (/_fakeapi/requests) must show the
// requests about the target on the intended server only, and no write at all on the other one.
import { sleep } from './cdp.mjs';

export async function smokeCrossCluster(page, { apiUrls }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[cross-cluster] ${text}`);
  const marks = {};
  const mark = async () => { for (const c of Object.keys(apiUrls)) marks[c] = (await (await fetch(`${apiUrls[c]}/_fakeapi/requests?after=999999999`)).json()).next; };
  const since = async c => (await (await fetch(`${apiUrls[c]}/_fakeapi/requests?after=${marks[c]}`)).json()).items;
  const palette = async text => { await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', text); await sleep(600); };
  const env = () => page.eval(`document.documentElement.dataset.env || ''`);
  const activate = async re => { await page.eval(`[...document.querySelectorAll('#tabbar [role=tab]')].find(t => ${re}.test(t.innerText.trim()))?.click()`); await sleep(1500); };
  const closeAll = async () => { for (let i = 0; i < 3; i++) { await page.press('Escape'); await sleep(200); } };

  // Runs act() with the other cluster's tab in front, then checks both request logs.
  async function check(label, { target, other, name, write, act, settle = 2500 }) {
    await mark();
    let error = null;
    try { await act(); } catch (e) { error = e.message; }
    await sleep(settle);
    const mine = (await since(target)).filter(r => r.path.includes(name));
    const theirs = await since(other);
    const theirName = theirs.filter(r => r.path.includes(name));
    const theirWrites = theirs.filter(r => !['GET', 'HEAD'].includes(r.method));
    const result = { label, error, intended: mine.length, intendedWrites: mine.filter(r => !['GET', 'HEAD'].includes(r.method)).map(r => `${r.method} ${r.path.split('?')[0]}`), otherAboutTarget: theirName.length, otherWrites: theirWrites.map(r => `${r.method} ${r.path.split('?')[0]}`) };
    done.push(result);
    if (error) fail(`${label}: could not run: ${error}`);
    else if (!mine.length) fail(`${label}: nothing about ${name} reached ${target}`);
    if (write && !result.intendedWrites.length) fail(`${label}: no write reached ${target}`);
    if (theirWrites.length) fail(`${label}: WRITE ON THE WRONG CLUSTER ${other}: ${result.otherWrites.join(', ')}`);
    if (theirName.length) fail(`${label}: ${theirName.length} request(s) about ${name} reached ${other}: ${theirName.slice(0, 3).map(r => `${r.method} ${r.path}`).join(', ')}`);
    await closeAll();
  }

  // Problems rows of a cluster: the smallest element after that cluster's header (and before the next
  // header) that holds the name and an Open button.
  const rowOf = (cluster, name) => `(() => {
    const heads = [...document.querySelectorAll('#main .problem-cluster')];
    const head = heads.find(h => new RegExp('^\\\\s*' + ${JSON.stringify(cluster)} + '\\\\b', 'i').test(h.innerText));
    const next = heads[heads.indexOf(head) + 1];
    const inside = e => head && (head.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_FOLLOWING) && (!next || (next.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_PRECEDING));
    const re = new RegExp('(^|\\\\s)' + ${JSON.stringify(name)} + '(\\\\s|$)');
    const rows = [...document.querySelectorAll('#main *')].filter(e => e.children.length > 2 && inside(e) && re.test(e.innerText || '') && [...e.querySelectorAll('button')].some(b => b.innerText.trim() === 'Open'));
    rows.sort((a, b) => a.innerText.length - b.innerText.length);
    return rows[0] || null; })()`;
  const rowButton = async (cluster, name, label) => {
    const ok = await page.eval(`(() => { const r = ${rowOf(cluster, name)}; if (!r) return 'no row'; const b = [...r.querySelectorAll('button')].find(b => b.innerText.trim() === ${JSON.stringify(label)} || (b.getAttribute('aria-label') || b.title || '').includes(${JSON.stringify(label)})); if (!b) return 'no button ' + ${JSON.stringify(label)}; b.setAttribute('data-x', 'go'); return ''; })()`);
    if (ok) throw new Error(ok);
    await page.click('[data-x=go]'); await page.eval(`document.querySelector('[data-x=go]')?.removeAttribute('data-x')`);
  };
  const problems = async () => { await page.click('.rail-button[data-section="problems"]'); await sleep(2500); };
  const drawerButton = async re => {
    await page.waitForFunction(`!document.querySelector('#drawer').classList.contains('hidden')`, { timeout: 8000 });
    await sleep(1200);
    const ok = await page.eval(`(() => { const b = [...document.querySelectorAll('#drawer button')].find(b => ${re}.test(b.innerText.trim())); if (!b) return false; b.click(); return true; })()`);
    if (!ok) throw new Error(`no ${re} button in the details`);
  };

  // Start: a prod tab and a staging tab, staging in front.
  await page.eval(`[...document.querySelectorAll('.context-choice')].find(c => /^\\s*prod\\b/.test(c.innerText)).click()`); await sleep(2500);
  await page.press('Control+t'); await sleep(500); await page.type('#switcher-search', 'staging'); await sleep(300); await page.press('Enter'); await sleep(3000);
  if (await env() !== 'staging') fail('could not open a staging tab');
  await problems();

  const job = 'nightly-report-29010120';
  await check('Problems: Open a prod Job from the staging tab', { target: 'prod', other: 'staging', name: job, act: () => rowButton('prod', job, 'Open') });
  await problems();
  await check('Problems: Snapshot of a prod Job', { target: 'prod', other: 'staging', name: job, act: async () => { await rowButton('prod', job, 'Snapshot'); }, settle: 4000 });
  await problems();
  // What changed? reads lists (no object name in the path): check where the timeline opened instead.
  await mark();
  try {
    await rowButton('prod', job, 'What changed'); await sleep(3000);
    const front = await page.eval(`(document.querySelector('#tabbar [role=tab][aria-selected=true]') || {}).innerText?.replace(/\\s+/g, ' ').trim() || ''`);
    const writes = (await since('staging')).filter(r => !['GET', 'HEAD'].includes(r.method));
    done.push({ label: 'Problems: What changed? for a prod Job', front, line: await env(), otherWrites: writes.length });
    if (await env() !== 'production' || !/^prod\b/.test(front)) fail(`What changed? for a prod Job opened "${front}" with the ${await env()} line`);
    if (writes.length) fail(`What changed?: WRITE ON THE WRONG CLUSTER staging`);
  } catch (e) { fail(`What changed?: ${e.message}`); }
  await closeAll();
  await problems();
  await check('Problems: Logs of a prod workload', { target: 'prod', other: 'staging', name: 'stranded-6b7c8d9f5', act: () => rowButton('prod', 'stranded', 'Logs'), settle: 4000 });
  await problems();
  await check('Problems: Expand… a prod claim (Review, Apply)', { target: 'prod', other: 'staging', name: 'data-nearly-full', write: true, settle: 3000, act: async () => {
    await rowButton('prod', 'data-nearly-full', 'Expand…'); await sleep(1500);
    const size = await page.eval(`(() => { const bump = v => String(v).replace(/(\\d+)Gi/, (_, n) => (Number(n) + 10) + 'Gi'); const i = document.querySelector('#action-dialog[open] input:not([type=hidden])'); if (i && i.type !== 'checkbox') { i.value = bump(i.value || i.placeholder || '50Gi'); i.dispatchEvent(new Event('input', { bubbles: true })); return true; } const t = document.querySelector('#action-dialog[open] textarea, #drawer textarea'); if (t) { t.value = t.value.replace(/storage: (\\d+)Gi/, (_, n) => 'storage: ' + (Number(n) + 10) + 'Gi'); t.dispatchEvent(new Event('input', { bubbles: true })); return true; } return false; })()`);
    if (!size) throw new Error('no size field or YAML after Expand…');
    for (const label of ['Review', 'Apply']) {
      await sleep(1500);
      const ok = await page.eval(`(() => { const b = [...document.querySelectorAll('dialog[open] button, #drawer button')].find(b => b.innerText.trim().startsWith(${JSON.stringify(label)}) && !b.disabled); if (!b) return false; b.click(); return true; })()`);
      if (!ok) throw new Error(`no enabled ${label} button`);
      await sleep(2000);
      if (await page.eval(`!!document.querySelector('dialog.guard-dialog[open]')`)) { await page.type('dialog.guard-dialog[open] input', await page.eval(`document.querySelector('dialog.guard-dialog[open] input').placeholder`)); await page.press('Enter'); }
    }
  } });
  await problems();
  await check('Diagnosis: Open ResourceQuota from a prod Deployment', { target: 'prod', other: 'staging', name: 'compute-quota', act: async () => { await rowButton('prod', 'quota-refused', 'Open'); await drawerButton(/ResourceQuota compute-quota/); } });

  // Ctrl+K from the staging tab, on prod.
  await activate(/^staging\s+Overview/);
  await check('Ctrl+K: open a prod pod from the staging tab', { target: 'prod', other: 'staging', name: 'app-1-7c66c444db-00001', act: async () => {
    await palette('app-1-7c66c444db-00001');
    await page.waitForFunction(`[...document.querySelectorAll('.command-cluster')].some(c => /^prod$/i.test((c.querySelector('.command-group') || {}).innerText?.trim() || '') && c.querySelector('.command-option'))`, { timeout: 15000 });
    await page.eval(`[...document.querySelectorAll('.command-cluster')].find(c => /^prod$/i.test(c.querySelector('.command-group').innerText.trim())).querySelector('.command-option').click()`);
  } });
  await activate(/^staging\s+Overview/);
  const command = async (text, cluster) => {
    await palette(text);
    await page.waitForFunction(`[...document.querySelectorAll('#command-results button')].some(b => b.innerText.includes(${JSON.stringify(text.split(' ')[1])}))`, { timeout: 15000 });
    const ok = await page.eval(`(() => { const b = [...document.querySelectorAll('#command-results button')].find(b => /^▶/.test(b.innerText.trim()) && new RegExp('\\\\b' + ${JSON.stringify(cluster)} + '\\\\b', 'i').test(b.innerText) && !new RegExp('\\\\b' + ${JSON.stringify(cluster === 'prod' ? 'staging' : 'prod')} + '\\\\b', 'i').test(b.innerText)); if (!b) return false; b.click(); return true; })()`);
    if (!ok) throw new Error(`no "${text}" command for ${cluster}`);
    await sleep(1500);
    if (await page.eval(`!!document.querySelector('dialog.guard-dialog[open]')`)) { await page.type('dialog.guard-dialog[open] input', await page.eval(`document.querySelector('dialog.guard-dialog[open] input').placeholder`)); await page.press('Enter'); }
  };
  await check('Ctrl+K command: restart a prod Deployment from the staging tab', { target: 'prod', other: 'staging', name: 'deployments/app-6', write: true, act: () => command('restart app-6', 'prod'), settle: 4000 });
  await activate(/^staging\s+Overview/);
  await check('Ctrl+K: Suspend or Resume a prod CronJob from the staging tab', { target: 'prod', other: 'staging', name: 'cronjobs/nightly-report', write: true, act: async () => {
    await palette('nightly-report');
    await page.waitForFunction(`[...document.querySelectorAll('.command-cluster')].some(c => /^prod$/i.test((c.querySelector('.command-group') || {}).innerText?.trim() || '') && [...c.querySelectorAll('.command-option')].some(o => /^nightly-report\\b/.test(o.innerText) && !/2901/.test(o.innerText)))`, { timeout: 15000 });
    await page.eval(`[...[...document.querySelectorAll('.command-cluster')].find(c => /^prod$/i.test(c.querySelector('.command-group').innerText.trim())).querySelectorAll('.command-option')].find(o => /^nightly-report\\b/.test(o.innerText) && !/2901/.test(o.innerText)).click()`);
    await drawerButton(/^\W*(Suspend|Resume)$/); // whichever its state offers
  } });
  // Fleet: a prod cell, then Compare (which reads both on purpose: no writes allowed anywhere).
  await activate(/^staging/);
  await palette('Fleet'); await page.press('Enter'); await sleep(6000);
  await check('Fleet: open the prod cell of app-1 from the staging tab', { target: 'prod', other: 'staging', name: 'deployments/app-1', act: async () => {
    const ok = await page.eval(`(() => { const r = [...document.querySelectorAll('#main tr')].find(r => r.innerText.split(/\\s+/).includes('app-1')); if (!r) return false; const cells = [...r.querySelectorAll('td button, td a, td[role=button], td.fleet-cell')]; const c = cells.find(c => /prod/i.test(c.title || c.getAttribute('aria-label') || '')) || cells[0]; if (!c) return false; c.click(); return true; })()`);
    if (!ok) throw new Error('no prod cell in the app-1 row');
  } });
  // Reverse: the prod tab in front, a command on staging. A production write here would be the worst case.
  await activate(/^prod/);
  if (await env() !== 'production') fail('could not bring a prod tab to the front');
  await check('Ctrl+K command: restart a staging Deployment from the prod tab', { target: 'staging', other: 'prod', name: 'deployments/app-6', write: true, act: () => command('restart app-6', 'staging'), settle: 4000 });
  return { failures, done };
}
