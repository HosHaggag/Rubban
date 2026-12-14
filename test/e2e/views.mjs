// Every view, in one theme: each sidebar leaf (groups expanded), each rail button, the views only
// the command palette reaches, and the logs of a short and a long, non-ASCII pod log. A view fails
// when its main pane is blank, still says Loading, throws, logs a console error or makes a failed
// request (HTTP >= 400, network error, broken WebSocket frame) that is not on the EXPECTED list.
import { sleep } from './cdp.mjs';

// Problems the fake cluster causes on purpose (kinds it does not serve), keyed by view.
const EXPECTED = {
  'nav: Fleet': [/applications\.argoproj\.io/, /status of 404/], // Argo CD is not installed
};

const norm = s => String(s || '').replace(/127\.0\.0\.1:\d+/g, 'HOST').replace(/token=[a-f0-9]+/g, 'token=T');
const describe = p => [
  ...p.console.map(c => 'console: ' + norm(c.text) + (c.url ? ' ' + norm(c.url) : '')),
  ...p.exceptions.map(e => 'exception: ' + norm(e.text).split('\n')[0]),
  ...p.failed.map(f => `request: ${f.method || ''} ${norm(f.url)} ${f.status || f.error}`),
];

export async function smokeViews(page, { theme, shot } = {}) {
  const failures = []; const views = [];
  const state = () => page.eval(`(() => { const t = (document.querySelector('#main') || {}).innerText || ''; return { len: t.trim().length, loading: /\\bLoading\\b/i.test(t) && t.length < 200 }; })()`);
  const visit = async (label, act) => {
    page.clearProblems();
    try { await act(); } catch (error) { failures.push(`[${theme}] ${label}: could not open: ${error.message}`); }
    await sleep(1500);
    let s = await state();
    if (s.loading) { await sleep(3000); s = await state(); }
    if (shot) await shot(label).catch(() => {});
    views.push(label);
    if (s.len < 15) failures.push(`[${theme}] ${label}: blank main pane`);
    if (s.loading) failures.push(`[${theme}] ${label}: still Loading after 4.5 s`);
    for (const problem of describe(page.problems())) {
      const allowed = (EXPECTED[label] || []).some(re => re.test(problem)) && !problem.startsWith('exception:');
      if (!allowed) failures.push(`[${theme}] ${label}: ${problem}`);
    }
  };
  for (let i = 0; i < 60; i++) {
    if (!await page.count('#navigation .nav-group[aria-expanded="false"]')) break;
    await page.click('#navigation .nav-group[aria-expanded="false"]'); await sleep(80);
  }
  const leaves = await page.eval(`[...document.querySelectorAll('#navigation .nav-item:not(.nav-group)')].map(e => e.innerText.trim())`);
  for (let i = 0; i < leaves.length; i++) {
    await visit('nav: ' + leaves[i], async () => {
      const at = await page.eval(`(() => { const e = [...document.querySelectorAll('#navigation .nav-item:not(.nav-group)')][${i}]; if (!e) return null; e.scrollIntoView({ block: 'center' }); const b = e.getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 }; })()`);
      if (!at) throw new Error('the sidebar item vanished');
      await page.mouse(at.x, at.y);
    });
    if (await page.eval(`!document.querySelector('#drawer').classList.contains('hidden')`)) await page.press('Escape');
  }
  for (const section of await page.eval(`[...document.querySelectorAll('.rail-button[data-section]')].map(e => e.dataset.section)`)) {
    await visit('rail: ' + section, () => page.click(`.rail-button[data-section="${section}"]`));
  }
  const palette = async text => { await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', text); await sleep(300); await page.press('Enter'); };
  for (const view of ['API resources', 'Clusters']) {
    await visit('palette: ' + view, () => palette(view));
    if (await page.eval(`document.querySelector('#command-dialog').open`)) await page.press('Escape');
  }
  // Pod 1 logs a few lines; pod 5 two thousand long lines with Arabic text, more than one pipe read.
  for (const pod of ['7c66c444db-00001', '7c66c444db-00005']) {
    await visit('logs: ' + pod, async () => {
      await palette('Pods'); await sleep(1500);
      await page.type('#main input.table-search', pod, { clear: true }); await sleep(800);
      await page.click('#main tbody tr'); await sleep(1200);
      await page.eval(`[...document.querySelectorAll('#drawer button')].find(b => /Logs/.test(b.innerText)).setAttribute('data-e2e', 'logs')`);
      await page.click('[data-e2e=logs]'); await sleep(4000);
      const text = await page.eval(`(document.querySelector('#dock') || {}).innerText || ''`);
      if (!/INFO /.test(text)) throw new Error('the log pane shows no log line');
      if (/Stream ended/.test(text)) throw new Error('the log stream ended while following');
    });
    await page.press('Escape');
  }
  return { views, failures };
}
