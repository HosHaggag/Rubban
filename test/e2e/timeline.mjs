// The Timeline's "likely related" mark on the incidents scenario's checkout Deployment (T-032): its
// revision 2 was rolled out 10 minutes before its new pod began to crash-loop, while a readiness
// warning series on its old pod had been running for three days. The rollout must be marked likely
// related to the crash loop (the mark's text names the restarts on checkout), and "Likely related
// only" must keep the rollout and the crash loop and hide the old warning series.
import { sleep } from './cdp.mjs';

const entries = page => page.eval(`[...document.querySelectorAll('#main .tl-entry')].filter(e => e.innerText.includes('checkout')).map(e => ({ related: e.classList.contains('related'), text: e.innerText.replace(/\\s+/g, ' ').slice(0, 300), why: e.querySelector('.tl-flag.related')?.title || '' }))`);

export async function smokeTimeline(page) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[timeline] ${text}`);
  await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'Timeline'); await sleep(500); await page.press('Enter');
  let list = [];
  for (let i = 0; i < 30; i++) { await sleep(500); list = await entries(page); if (list.some(e => /checkout rolled out revision 2/.test(e.text)) && list.some(e => /CrashLoopBackOff/.test(e.text))) break; }
  const rollout = list.find(e => /checkout rolled out revision 2/.test(e.text));
  if (!rollout) { fail(`no "checkout rolled out revision 2" entry within 15 s (checkout entries: ${list.map(e => e.text.slice(0, 60)).join(' | ') || 'none'})`); return { failures, done }; }
  if (!list.some(e => /Unhealthy ×40/.test(e.text))) fail('the three-day readiness warning series on checkout is not on the Timeline, so the check proves nothing');
  if (!rollout.related) fail(`the rollout is not marked likely related: "${rollout.text}"`);
  else if (!/min before \d+ (restarts|warnings and restarts) on checkout/i.test(rollout.why)) fail(`the likely related mark does not name the restarts on checkout: "${rollout.why}"`);
  else done.push(`rollout likely related ("${rollout.why}")`);
  // Likely related only: the rollout and the crash loop stay, the old warning series goes.
  const toggled = await page.eval(`(() => { const l = [...document.querySelectorAll('#main label')].find(l => /Likely related only/.test(l.innerText)); const box = l?.querySelector('input'); if (!box) return false; box.click(); return true; })()`);
  if (!toggled) fail('no "Likely related only" toggle');
  else {
    await sleep(1000);
    const only = await entries(page);
    if (!only.some(e => /checkout rolled out revision 2/.test(e.text))) fail('"Likely related only" hides the checkout rollout');
    else if (!only.some(e => /CrashLoopBackOff|restarted/.test(e.text))) fail('"Likely related only" hides the checkout crash loop');
    else if (only.some(e => /Unhealthy ×40/.test(e.text))) fail('"Likely related only" keeps the three-day-old warning series');
    else done.push('likely related only');
    await page.eval(`[...document.querySelectorAll('#main label')].find(l => /Likely related only/.test(l.innerText))?.querySelector('input')?.click()`);
  }
  for (const p of page.problems().exceptions) fail(`exception ${p.text.split('\n')[0]}`);
  return { failures, done };
}
