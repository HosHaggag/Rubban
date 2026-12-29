// End-to-end test of Rubban in a headless browser against the fake API server. See README.md.
//
//   npm run test:e2e                      both themes
//   npm run test:e2e -- --themes dark     one theme
//   npm run test:e2e -- --shots DIR       keep a screenshot of every view and incident
//   npm run test:e2e -- --refusal         only check that it refuses to run beside another context
//   npm run test:e2e -- --only a,b        only the phases named (--a-only is the same for one)
//   npm run test:e2e -- --no-a            every phase but that one
//
// The phases, in the order they run: themes (every view and incident), timeline, rollout, prometheus,
// sessions (pod terminal and port forward), faults, the one-cluster files of scenarios/ by their
// names, firstload (10,000 pods), clusters (two clusters), the two-cluster files of scenarios/.
// Each phase stands alone, so several runs with different --only lists can go side by side.
import { existsSync, mkdirSync, readdirSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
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

// A file in scenarios/ exports `scenarios`, a list of { name, clusters, launch, run(page, tools) }:
// clusters is 1 (default) or 2, launch holds options for the browser, and run answers
// { failures, done }. Adding a scenario is adding a file.
const SCENARIOS = join(dirname(fileURLToPath(import.meta.url)), 'scenarios');
const scenarios = [];
for (const file of existsSync(SCENARIOS) ? readdirSync(SCENARIOS).filter(name => name.endsWith('.mjs')).sort() : []) scenarios.push(...(await import(pathToFileURL(join(SCENARIOS, file)).href)).scenarios);
const PHASES = new Set(['themes', 'timeline', 'rollout', 'prometheus', 'sessions', 'faults', 'firstload', 'clusters', ...scenarios.map(s => s.name)]);
const only = new Set([...flag('--only', '').split(','), ...args.map(arg => /^--(.+)-only$/.exec(arg)?.[1] || '')].filter(Boolean));
const left = new Set(args.map(arg => /^--no-(.+)$/.exec(arg)?.[1] || '').filter(Boolean));
for (const name of [...only, ...left]) if (!PHASES.has(name)) { console.error(`There is no phase "${name}". Phases: ${[...PHASES].join(', ')}.`); process.exit(2); }
const runs = name => (!only.size || only.has(name)) && !left.has(name);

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

// A page on the stack with the onboarding tour skipped, as a user can. choose: open the cluster and
// give it settle ms to draw.
async function openRubban(b, stack, { choose = true, settle = 1500 } = {}) {
  const page = await b.newPage();
  await page.goto(stack.url);
  await page.waitForFunction(`document.documentElement.dataset.ready === 'true'`, { timeout: 30000 });
  // On a data folder that has not seen it, the tour opens 600 ms after the page is ready. It lies over
  // everything, so one that came unnoticed would keep every click of the run from the page.
  for (const end = Date.now() + 1500; Date.now() < end && !await page.count('.tour-card');) await sleep(100);
  if (await page.count('.tour-card')) {
    await page.eval(`[...document.querySelectorAll('.tour-card button')].find(b => b.innerText.trim() === 'Skip tour').click()`);
    await sleep(500);
    if (await page.count('.tour-card')) throw new Error('the onboarding tour did not close on Skip tour');
  }
  if (choose) { await chooseFakeapi(page); await sleep(settle); }
  return page;
}

// Prints one phase's outcome and remembers a failure for the exit code.
function report(name, failures, done, unit = 'checked') {
  console.log(`${name}: ${done.length} ${unit}${done.length ? ` (${done.join('; ')})` : ''}, ${failures.length} failure(s)`);
  for (const f of failures) console.log('  ' + f);
  if (failures.length) code = 1;
}

// Each scenario gets a browser of its own, on a page that remembers nothing of the one before.
async function runScenarios(stack, clusters) {
  for (const scenario of scenarios.filter(s => (s.clusters || 1) === clusters && runs(s.name))) {
    await stack.clearUiState();
    const b = await launch({ theme: 'light', browser, ...(scenario.launch || {}) });
    try {
      const page = await openRubban(b, stack, { choose: clusters === 1 });
      const tools = { ...stack, stack, launch: options => launch({ theme: 'light', browser, ...options }), open: (other, options) => openRubban(other, stack, options) };
      const { failures, done } = await scenario.run(page, tools);
      for (const p of page.problems().exceptions) failures.push(`[${scenario.name}] exception ${p.text.split('\n')[0]}`);
      report(scenario.name, failures, done);
    } finally { await b.close(); }
  }
}

async function runTheme(stack, theme) {
  const b = await launch({ theme, browser });
  try {
    const page = await openRubban(b, stack);
    const shot = shots ? async label => { mkdirSync(join(shots, theme), { recursive: true }); await page.screenshot(join(shots, theme, label.replace(/[^a-z0-9]+/gi, '-').toLowerCase() + '.png')); } : null;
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
  const single = ['timeline', 'rollout', 'prometheus', 'sessions', 'faults'].some(runs);
  if (runs('themes') || single || scenarios.some(s => (s.clusters || 1) === 1 && runs(s.name))) {
    stack = await startStack();
    console.log(`fake cluster and rubban web up at ${stack.url} (contexts: fakeapi only)`);
    const results = runs('themes') ? await Promise.all(themes.map(theme => runTheme(stack, theme))) : [];
    for (const r of results) {
      console.log(`${r.theme}: ${r.views} views, ${r.incidents} incidents checked${r.snapshot.done.length ? `, ${r.snapshot.done.length} snapshots read for credentials` : ''}, ${r.failures.length} failure(s)`);
      for (const k of r.snapshot.known) console.log('  known: ' + k);
      for (const f of r.failures) console.log('  ' + f);
    }
    if (results[0]?.uncovered.length) console.log(`incidents with no expected Problems row or Diagnosis yet: ${results[0].uncovered.join(', ')}`);
    code = results.some(r => r.failures.length) ? 1 : 0;
    if (single) {
      // A fresh browser on the same cluster: the rollout card, then the cluster misbehaving.
      await stack.clearUiState();
      const b = await launch({ theme: 'light', browser });
      try {
        const page = await openRubban(b, stack);
        if (runs('timeline')) { const r = await smokeTimeline(page); report('timeline', r.failures, r.done, 'checks'); }
        if (runs('rollout')) { const r = await smokeRollout(page, { apiUrl: stack.apiUrl }); report('rollout card', r.failures, r.done, 'steps checked'); }
        if (runs('prometheus')) { const r = await smokePrometheus(page, { apiUrl: stack.apiUrl }); report('prometheus', r.failures, r.done, 'checks'); }
        if (runs('sessions')) { const r = await smokeSessions(page, { apiUrl: stack.apiUrl, url: stack.url, token: stack.token }); report('pod terminal and port forward', r.failures, r.done, 'steps checked'); }
        if (runs('faults')) {
          const r = await smokeFaults(page, { apiUrl: stack.apiUrl });
          for (const p of page.problems().exceptions) r.failures.push(`[faults] exception ${p.text.split('\n')[0]}`);
          report('faults', r.failures, r.done.map(d => `${d.rate}/s, back in ${d.recovered ?? '-'} s`), 'injected');
        }
      } finally { await b.close(); }
    }
    await runScenarios(stack, 1);
    stack.stop(); stack = null;
  }
  if (runs('firstload')) {
    // A big list on a slow API server: the first rows come while the rest arrives.
    stack = await startStack({ pods: 10000, namespaces: 20, churn: 5, clusters: [{ name: 'fakeapi', flags: ['-page-delay', '100ms'] }] });
    const b = await launch({ theme: 'light', browser });
    try {
      const page = await openRubban(b, stack, { settle: 500 });
      const first = await smokeFirstLoad(page);
      console.log(`first load at 10,000 pods: first row ${first.timings?.firstRow} ms, complete ${first.timings?.synced} ms, ${first.failures.length} failure(s)`);
      for (const f of first.failures) console.log('  ' + f);
      if (first.failures.length) code = 1;
    } finally { await b.close(); }
    stack.stop(); stack = null;
  }
  if (runs('clusters') || scenarios.some(s => s.clusters === 2 && runs(s.name))) {
    // Phase two: two clusters, prod and staging with drift, in one light-theme browser.
    stack = await startStack({ clusters: [{ name: 'prod', flags: ['-incidents', '-gitops', '-consoles'] }, { name: 'staging', flags: ['-variant', 'staging', '-gitops', '-consoles'] }] });
    console.log(`two clusters up at ${stack.url} (contexts: prod, staging only)`);
    await runScenarios(stack, 2);
    if (runs('clusters')) {
      await stack.clearUiState();
      const b = await launch({ theme: 'light', browser });
      try {
        const page = await openRubban(b, stack, { choose: false });
        const failures = await smokeClusters(page, { apiUrls: stack.apiUrls });
        for (const problem of page.problems().exceptions) failures.push(`[clusters] exception ${problem.text.split('\n')[0]}`);
        // A fresh browser (no tabs yet) for the request-level cross-cluster checks.
        await stack.clearUiState();
        const b2 = await launch({ theme: 'light', browser });
        try {
          const page2 = await openRubban(b2, stack, { choose: false });
          const cross = await smokeCrossCluster(page2, { apiUrls: stack.apiUrls });
          failures.push(...cross.failures);
          console.log(`cross-cluster: ${cross.done.length} actions checked at request level`);
        } finally { await b2.close(); }
        // Another fresh browser for Helm and Argo CD dialogs, bulk delete and the drawer race.
        await stack.clearUiState();
        const b3 = await launch({ theme: 'light', browser });
        try {
          const page3 = await openRubban(b3, stack, { choose: false });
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
  }
} catch (error) {
  console.error(error.message);
  code = 2;
} finally {
  stopAll();
}
console.log(`${code === 0 ? 'PASS' : 'FAIL'} in ${Math.round((Date.now() - started) / 1000)} s`);
process.exit(code);
