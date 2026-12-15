// End-to-end test of Rubban in a headless browser against the fake API server. See README.md.
//
//   npm run test:e2e                      both themes
//   npm run test:e2e -- --themes dark     one theme
//   npm run test:e2e -- --shots DIR       keep a screenshot of every view and incident
//   npm run test:e2e -- --refusal         only check that it refuses to run beside another context
//   npm run test:e2e -- --no-clusters     skip the two-cluster phase
//   npm run test:e2e -- --no-firstload    skip the 10,000-pod first-load phase
//   npm run test:e2e -- --no-faults       skip the fault-injection phase
//   npm run test:e2e -- --no-prometheus   skip the Prometheus phase (Metrics page, a pod's Metrics tab, Rightsizing history)
//   npm run test:e2e -- --no-sessions     skip the pod terminal and port-forward phase
//   npm run test:e2e -- --sessions-only   only the pod terminal and port-forward phase
import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { launch, findBrowser, sleep } from './cdp.mjs';
import { startStack } from './stack.mjs';
import { smokeViews } from './views.mjs';
import { smokeIncidents } from './incidents.mjs';
import { checkRefusal } from './refusal.mjs';
import { smokeClusters } from './clusters.mjs';
import { smokeCrossCluster } from './crosscluster.mjs';
import { smokeGitOps } from './gitops.mjs';
import { smokeFirstLoad } from './firstload.mjs';
import { smokePrometheus } from './prometheus.mjs';
import { smokeTimeline } from './timeline.mjs';
import { smokeMovedForward } from './moved.mjs';
import { smokeSnapshot } from './snapshot.mjs';
import { smokeFaults } from './faults.mjs';
import { smokeRollout } from './rollout.mjs';
import { smokeSessions } from './sessions.mjs';

const args = process.argv.slice(2);
const flag = (name, fallback) => { const i = args.indexOf(name); return i >= 0 ? args[i + 1] : fallback; };
const themes = flag('--themes', 'light,dark').split(',').filter(Boolean);
const shots = flag('--shots', '');

let browser;
if (!args.includes('--refusal')) { try { browser = findBrowser(); } catch (error) { console.error(error.message); process.exit(2); } }

// A fresh data folder opens on the cluster choices, which appear once /api/contexts has answered (it
// runs kubectl): wait for them, or for a cluster already chosen, instead of looking once at a fixed
// moment, which on a busy machine skipped the click and then waited for a cluster nobody chose.
async function chooseFakeapi(page) {
  const chosen = `/fakeapi/.test(document.querySelector('#context-switcher')?.innerText || '')`;
  try { await page.waitForFunction(`!!document.querySelector('.context-choice') || ${chosen}`, { timeout: 30000 }); } catch { throw new Error('neither the cluster choices nor a chosen cluster appeared within 30 s of the start'); }
  if (await page.count('.context-choice')) await page.click('.context-choice');
  try { await page.waitForFunction(chosen, { timeout: 30000 }); } catch { throw new Error('fakeapi was chosen but the header did not show it within 30 s'); }
}

async function runTheme(stack, theme) {
  const b = await launch({ theme, browser });
  try {
    const page = await b.newPage();
    const shot = shots ? async label => { mkdirSync(join(shots, theme), { recursive: true }); await page.screenshot(join(shots, theme, label.replace(/[^a-z0-9]+/gi, '-').toLowerCase() + '.png')); } : null;
    await page.goto(stack.url);
    await page.waitFor('#context-switcher', { visible: false });
    await sleep(1500);
    // A fresh data folder means a first start: the onboarding tour opens. Skip it, as a user can.
    if (await page.count('.tour-card')) {
      await page.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
      await sleep(500);
      if (await page.count('.tour-card')) throw new Error('the onboarding tour did not close on Skip tour');
    }
    await chooseFakeapi(page);
    await sleep(1500);
    const failures = [];
    for (const problem of page.problems().exceptions) failures.push(`[${theme}] start: exception ${problem.text.split('\n')[0]}`);
    const views = await smokeViews(page, { theme, shot });
    const incidents = await smokeIncidents(page, { theme, fakeBin: stack.fakeBin, shot });
    // Snapshot redaction does not depend on the theme: once, in the first theme.
    const snapshot = theme === themes[0] ? await smokeSnapshot(page, { fakeBin: stack.fakeBin }) : { failures: [], known: [], done: [] };
    return { theme, views: views.views.length, incidents: incidents.checked.length, uncovered: incidents.uncovered, snapshot, failures: [...failures, ...views.failures, ...incidents.failures, ...snapshot.failures] };
  } finally { await b.close(); }
}

const started = Date.now();
let stack;
let code = 0;
const stopAll = () => { if (stack) stack.stop(); };
for (const sig of ['SIGINT', 'SIGTERM']) process.once(sig, () => { stopAll(); process.exit(130); });
try {
  if (args.includes('--refusal')) {
    const problem = await checkRefusal();
    console.log(problem ? `FAIL: ${problem}` : 'PASS: it refused to run with a second context visible');
    process.exit(problem ? 1 : 0);
  }
  stack = await startStack();
  console.log(`fake cluster and rubban web up at ${stack.url} (contexts: fakeapi only)`);
  const sessionsOnly = args.includes('--sessions-only');
  const results = sessionsOnly ? [] : await Promise.all(themes.map(theme => runTheme(stack, theme)));
  for (const r of results) {
    console.log(`${r.theme}: ${r.views} views, ${r.incidents} incidents checked${r.snapshot.done.length ? `, ${r.snapshot.done.length} snapshots read for credentials` : ''}, ${r.failures.length} failure(s)`);
    for (const k of r.snapshot.known) console.log('  known: ' + k);
    for (const f of r.failures) console.log('  ' + f);
  }
  if (results[0]?.uncovered.length) console.log(`incidents with no expected Problems row or Diagnosis yet: ${results[0].uncovered.join(', ')}`);
  code = results.some(r => r.failures.length) ? 1 : 0;
  {
    // A fresh browser on the same cluster: the rollout card, then the cluster misbehaving.
    const b = await launch({ theme: 'light', browser });
    try {
      const page = await b.newPage();
      await page.goto(stack.url); await page.waitFor('#context-switcher', { visible: false }); await sleep(1500);
      if (await page.count('.tour-card')) await page.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
      await chooseFakeapi(page);
      await sleep(1500);
      if (!sessionsOnly) {
        const timeline = await smokeTimeline(page);
        console.log(`timeline: ${timeline.done.length} checks (${timeline.done.join(', ')}), ${timeline.failures.length} failure(s)`);
        for (const f of timeline.failures) console.log('  ' + f);
        if (timeline.failures.length) code = 1;
        const rollout = await smokeRollout(page, { apiUrl: stack.apiUrl });
        console.log(`rollout card: ${rollout.done.length} steps checked, ${rollout.failures.length} failure(s)`);
        for (const f of rollout.failures) console.log('  ' + f);
        if (rollout.failures.length) code = 1;
      }
      if (!args.includes('--no-prometheus') && !sessionsOnly) {
        const prometheus = await smokePrometheus(page, { apiUrl: stack.apiUrl });
        console.log(`prometheus: ${prometheus.done.length} checks (${prometheus.done.join(', ')}), ${prometheus.failures.length} failure(s)`);
        for (const f of prometheus.failures) console.log('  ' + f);
        if (prometheus.failures.length) code = 1;
      }
      if (!args.includes('--no-sessions')) {
        const sessions = await smokeSessions(page, { apiUrl: stack.apiUrl, url: stack.url, token: stack.token });
        console.log(`pod terminal and port forward: ${sessions.done.length} steps checked (${sessions.done.join('; ')}), ${sessions.failures.length} failure(s)`);
        for (const f of sessions.failures) console.log('  ' + f);
        if (sessions.failures.length) code = 1;
      }
      if (!args.includes('--no-faults') && !sessionsOnly) {
        const faults = await smokeFaults(page, { apiUrl: stack.apiUrl });
        for (const p of page.problems().exceptions) faults.failures.push(`[faults] exception ${p.text.split('\n')[0]}`);
        console.log(`faults: ${faults.done.length} faults injected, ${faults.failures.length} failure(s)${faults.done.length ? ` (${faults.done.map(d => `${d.rate}/s, back in ${d.recovered ?? '-'} s`).join('; ')})` : ''}`);
        for (const f of faults.failures) console.log('  ' + f);
        if (faults.failures.length) code = 1;
      }
    } finally { await b.close(); }
  }
  stack.stop(); stack = null;
  if (!args.includes('--no-firstload') && !sessionsOnly) {
    // A big list on a slow API server: the first rows come while the rest arrives.
    stack = await startStack({ pods: 10000, namespaces: 20, churn: 5, clusters: [{ name: 'fakeapi', flags: ['-page-delay', '100ms'] }] });
    const b = await launch({ theme: 'light', browser });
    try {
      const page = await b.newPage();
      await page.goto(stack.url); await page.waitFor('#context-switcher', { visible: false }); await sleep(1500);
      if (await page.count('.tour-card')) await page.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
      await chooseFakeapi(page);
      await sleep(500);
      const first = await smokeFirstLoad(page);
      console.log(`first load at 10,000 pods: first row ${first.timings?.firstRow} ms, complete ${first.timings?.synced} ms, ${first.failures.length} failure(s)`);
      for (const f of first.failures) console.log('  ' + f);
      if (first.failures.length) code = 1;
    } finally { await b.close(); }
    stack.stop(); stack = null;
  }
  if (!args.includes('--no-clusters') && !sessionsOnly) {
    // Phase two: two clusters, prod and staging with drift, in one light-theme browser.
    stack = await startStack({ clusters: [{ name: 'prod', flags: ['-incidents', '-gitops'] }, { name: 'staging', flags: ['-variant', 'staging', '-gitops'] }] });
    console.log(`two clusters up at ${stack.url} (contexts: prod, staging only)`);
    const b = await launch({ theme: 'light', browser });
    try {
      const page = await b.newPage();
      await page.goto(stack.url); await page.waitFor('#context-switcher', { visible: false }); await sleep(1500);
      if (await page.count('.tour-card')) await page.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
      await sleep(500);
      const failures = await smokeClusters(page, { apiUrls: stack.apiUrls });
      for (const problem of page.problems().exceptions) failures.push(`[clusters] exception ${problem.text.split('\n')[0]}`);
      // A fresh browser (no tabs yet) for the request-level cross-cluster checks.
      const b2 = await launch({ theme: 'light', browser });
      try {
        const page2 = await b2.newPage();
        await page2.goto(stack.url); await page2.waitFor('#context-switcher', { visible: false }); await sleep(1500);
        if (await page2.count('.tour-card')) await page2.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
        await sleep(500);
        const cross = await smokeCrossCluster(page2, { apiUrls: stack.apiUrls });
        failures.push(...cross.failures);
        console.log(`cross-cluster: ${cross.done.length} actions checked at request level`);
      } finally { await b2.close(); }
      // Another fresh browser for Helm and Argo CD dialogs, bulk delete and the drawer race.
      const b3 = await launch({ theme: 'light', browser });
      try {
        const page3 = await b3.newPage();
        await page3.goto(stack.url); await page3.waitFor('#context-switcher', { visible: false }); await sleep(1500);
        if (await page3.count('.tour-card')) await page3.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
        await sleep(500);
        const gitops = await smokeGitOps(page3, { apiUrls: stack.apiUrls, url: stack.url, token: stack.token });
        failures.push(...gitops.failures);
        for (const p of page3.problems().exceptions) failures.push(`[gitops] exception ${p.text.split('\n')[0]}`);
        const skipped = gitops.done.find(d => /skipped/.test(d.label));
        console.log(`gitops: ${gitops.done.length} Helm, Argo CD, bulk and drawer actions checked at request level${skipped ? ` (${skipped.label}: ${skipped.note})` : ''}`);
      } finally { await b3.close(); }
      // Last, as it rewrites prod's kubeconfig (and puts it back).
      const moved = await smokeMovedForward({ url: stack.url, token: stack.token, apiUrls: stack.apiUrls, kubeconfigs: stack.kubeconfigs });
      failures.push(...moved.failures);
      console.log(`moved forward: ${moved.done.length} steps checked (${moved.done.join('; ')})`);
      console.log(`two clusters: ${failures.length} failure(s)`);
      for (const f of failures) console.log('  ' + f);
      if (failures.length) code = 1;
    } finally { await b.close(); }
  }
} catch (error) {
  console.error(error.message);
  code = 2;
} finally {
  stopAll();
}
console.log(`${code === 0 ? 'PASS' : 'FAIL'} in ${Math.round((Date.now() - started) / 1000)} s`);
process.exit(code);
