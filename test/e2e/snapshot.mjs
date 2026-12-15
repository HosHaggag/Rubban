// The incident report keeps credentials out. The fake server's incidents namespace has a
// crash-looping Deployment, leaky-app, whose env, command line, arguments, annotations, events,
// termination message and logs carry credentials in the common shapes; every value holds a canary
// "LEAKnn" (fakeapi -print-secret-shapes says where each one sits). Snapshot is taken for the
// Deployment from its Problems row (a real click), for its pod and for the namespace, and the
// Markdown that Copy Markdown puts on the clipboard must hold no canary.
//
// KNOWN lists the canaries of open bug reports: they are printed, not failed, so the run stays
// useful until they are fixed. A known canary that no longer leaks is reported so it can be removed.
import { execFileSync } from 'node:child_process';
import { sleep } from './cdp.mjs';

const KNOWN = {
  // None open: T-027, T-028, T-029 and T-030 are fixed, so each of their canaries fails the run.
};

const POD = 'leaky-app-5d8f7c9b6-k2x7q';
// The fake's log also echoes a request body with ```, ~~~~, an image and </details>: it must stay in the log's code block.
const MARKUP = 'tracker.example';
const MARKUP_BUG = 'T-034';

// Lines of Markdown outside any fenced code block (CommonMark: a fence closes only with the same
// character, at least as long).
function outsideFences(markdown) {
  const out = []; let open = null;
  for (const line of markdown.split('\n')) {
    const m = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
    if (open) { if (m && m[1][0] === open[0] && m[1].length >= open.length && !m[2].trim()) open = null; continue; }
    if (m && !(m[1][0] === '`' && m[2].includes('`'))) { open = m[1]; continue; }
    out.push(line);
  }
  return out;
}


async function markdownOf(page, open) {
  await page.eval(`window.__e2eMarkdown = ''`);
  await open();
  let ready = false;
  for (let i = 0; i < 60 && !ready; i++) {
    await sleep(500);
    ready = await page.eval(`!![...document.querySelectorAll('dialog[open] button')].find(b => b.innerText.trim() === 'Copy Markdown' && !b.disabled) && !document.querySelector('dialog[open] .loading, dialog[open] [aria-busy="true"]')`);
  }
  if (!ready) return null;
  await sleep(3000); // log tails arrive after the report opens
  await page.eval(`[...document.querySelectorAll('dialog[open] button')].find(b => b.innerText.trim() === 'Copy Markdown').click()`);
  await sleep(500);
  const markdown = await page.eval('window.__e2eMarkdown');
  await page.press('Escape'); await sleep(600);
  return markdown;
}

export async function smokeSnapshot(page, { fakeBin } = {}) {
  const shapes = JSON.parse(execFileSync(fakeBin, ['-print-secret-shapes'], { encoding: 'utf8' }));
  const failures = []; const known = []; const done = [];
  // Copy Markdown writes to the clipboard; keep the text instead.
  await page.eval(`navigator.clipboard.writeText = text => { window.__e2eMarkdown = text; return Promise.resolve(); }`);
  const viaModule = target => () => page.eval(`import('/snapshot.js').then(m => m.openSnapshot(${JSON.stringify({ context: 'fakeapi', namespace: 'incidents', ...target })}))`);
  const targets = [
    ['Deployment leaky-app (Problems row)', async () => {
      await page.click('.rail-button[data-section="problems"]'); await sleep(2500);
      const found = await page.eval(`(() => { const rows = [...document.querySelectorAll('#main *')].filter(e => e.children.length > 2 && /(^|\\s)leaky-app(\\s|$)/.test(e.innerText || '') && [...e.querySelectorAll('button')].some(b => b.innerText.trim() === 'Snapshot')); rows.sort((a, b) => a.innerText.length - b.innerText.length); const button = rows[0] && [...rows[0].querySelectorAll('button')].find(b => b.innerText.trim() === 'Snapshot'); if (!button) return false; button.setAttribute('data-e2e', 'snapshot'); return true; })()`);
      if (!found) throw new Error('no Problems row for leaky-app with a Snapshot button');
      await page.click('[data-e2e="snapshot"]');
      await page.eval(`document.querySelector('[data-e2e="snapshot"]')?.removeAttribute('data-e2e')`);
    }],
    [`Pod ${POD}`, viaModule({ resource: 'pods', name: POD })],
    ['Namespace incidents', viaModule({ resource: 'namespaces', name: 'incidents' })],
  ];
  const stillKnown = new Set(); let markupKnown = false;
  for (const [label, open] of targets) {
    let markdown;
    try { markdown = await markdownOf(page, open); } catch (error) { failures.push(`[snapshot] ${label}: ${error.message}`); continue; }
    if (!markdown) { failures.push(`[snapshot] ${label}: the report did not open or Copy Markdown gave nothing`); continue; }
    if (!markdown.includes('‹redacted›')) failures.push(`[snapshot] ${label}: nothing was redacted at all`);
    const leaks = [...new Set(markdown.match(/LEAK\d\d/g) || [])].sort();
    for (const canary of leaks) {
      const line = markdown.split('\n').find(l => l.includes(canary)).trim().slice(0, 140);
      if (KNOWN[canary]) stillKnown.add(canary); else failures.push(`[snapshot] ${label}: a credential is in the report, ${canary} (${shapes[canary] || 'unknown canary'}): ${line}`);
    }
    if (outsideFences(markdown).some(line => line.includes(MARKUP))) {
      if (MARKUP_BUG) markupKnown = true; else failures.push(`[snapshot] ${label}: a log line escapes its code block (the fake's request-body echo with ${MARKUP} renders as Markdown)`);
    }
    done.push({ label, chars: markdown.length, leaks: leaks.length });
  }
  const bugs = {}; for (const canary of [...stillKnown].sort()) (bugs[KNOWN[canary]] ||= []).push(canary);
  for (const [bug, canaries] of Object.entries(bugs)) known.push(`${bug} still leaks ${canaries.join(' ')}`);
  if (MARKUP_BUG) known.push(markupKnown ? `${MARKUP_BUG} still lets a log line escape its code block` : `${MARKUP_BUG} no longer reproduces: set MARKUP_BUG to '' in test/e2e/snapshot.mjs`);
  for (const canary of Object.keys(KNOWN)) if (!stillKnown.has(canary)) known.push(`${canary} no longer leaks: remove it from KNOWN in test/e2e/snapshot.mjs`);
  return { failures, known, done };
}
