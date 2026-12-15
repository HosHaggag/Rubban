// A cluster that misbehaves: the fake API server's fault injection (POST /_fakeapi/faults, see
// docs/perf.md "Faults") against the Pods view. For each fault:
// - the request rate during the fault stays low, in all and per path (no tight retry loop; T-026
//   was 2,375 requests a second under repeated 410 Gone, about 300 a second to one path);
// - where the fault leaves no watch running (error statuses with the open watches dropped into
//   them), the view stops saying "Live" within a few seconds;
// - when the fault ends, the view comes back to Live by itself, with rows and no notice.
import { sleep } from './cdp.mjs';

// [label, fault query, also drop the open watches, seconds the fault lasts, the view must stop saying Live]
const SCENARIOS = [
  ['503 Service Unavailable, watches dropped', 'status=503&for=12s', true, 12, true],
  ['429 Too Many Requests (Retry-After 3), watches dropped', 'status=429&retry-after=3&for=12s', true, 12, true],
  ['500 on new pod watches, watches dropped', 'status=500&resource=pods&watch=1&for=12s', true, 12, true],
  ['watches dropped', 'drop=1', false, 4, false],
  ['410 Gone on every new watch, watches dropped', 'gone=1&for=10s', true, 10, false],
  ['next list cut half way, watches dropped', 'cut=1', true, 6, false],
  ['slow lists (6 s), relists forced by 410', 'slow=6s&for=20s', false, 14, false],
];
const MAX_RATE = 100;       // requests a second during a fault, all kinds together (a few dozen kinds are watched)
const MAX_PATH_RATE = 5;    // requests a second to any one path (a list and a watch of one kind, a few watchers)
const NOT_LIVE_AFTER = 8;   // seconds into a fault that stops every watch
const RECOVER_WITHIN = 40;  // seconds after the fault ends

export async function smokeFaults(page, { apiUrl } = {}) {
  const failures = []; const done = [];
  const fault = q => fetch(`${apiUrl}/_fakeapi/faults?${q}`, { method: 'POST' }).then(r => { if (!r.ok) throw new Error(`fault ${q}: HTTP ${r.status}`); });
  const lastSeq = async () => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=999999999`)).json()).next;
  const requestsAfter = async n => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=${n}`)).json()).items || [];
  const state = () => page.eval(`({ live: [...document.querySelectorAll('.live-status')].filter(e => e.offsetParent).map(e => e.innerText.trim() + ' ' + e.className).join(' | '), notice: [...document.querySelectorAll('.live-notice-slot, .banner, [role=alert]')].filter(e => e.offsetParent && e.innerText.trim()).map(e => e.innerText.replace(/\\s+/g, ' ').trim().slice(0, 140)).join(' || '), rows: document.querySelectorAll('#main tbody tr').length })`);
  const isLive = s => /\blive\b/i.test(s.live) && !/stale|reconnect|offline|error|paused|loading/i.test(s.live);
  const healthy = s => isLive(s) && !s.notice && s.rows > 0;

  await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'Pods'); await sleep(300); await page.press('Enter');
  await sleep(4000);
  const start = await state();
  if (!healthy(start)) return { failures: [`[faults] the Pods view is not live before any fault: ${JSON.stringify(start)}`], done };

  for (const [label, query, drop, seconds, mustLeaveLive] of SCENARIOS) {
    const fail = text => failures.push(`[faults] ${label}: ${text}`);
    await fault('clear=1'); await sleep(1000);
    const before = await lastSeq();
    await fault(query);
    if (drop) await fault('drop=1');
    if (query.startsWith('slow=')) await fault('gone=1&for=2s');
    let liveTooLong = null;
    for (let t = 2; t <= seconds; t += 2) {
      await sleep(2000);
      const s = await state();
      if (mustLeaveLive && t >= NOT_LIVE_AFTER && isLive(s) && !liveTooLong) liveTooLong = `${t} s into the fault it still says "${s.live}"`;
    }
    const during = await requestsAfter(before);
    await fault('clear=1');
    const rate = during.length / seconds;
    const byPath = {}; for (const r of during) { const k = String(r.path).split('?')[0]; byPath[k] = (byPath[k] || 0) + 1; }
    const top = Object.entries(byPath).sort((a, b) => b[1] - a[1]);
    const most = top.slice(0, 3).map(([k, v]) => `${k} ${v}`).join(', ');
    if (rate > MAX_RATE) fail(`${during.length} requests in ${seconds} s (${rate.toFixed(0)}/s, at most ${MAX_RATE}/s expected): a retry loop? Most: ${most}`);
    else if (top.length && top[0][1] / seconds > MAX_PATH_RATE) fail(`${top[0][1]} requests to ${top[0][0]} in ${seconds} s (at most ${MAX_PATH_RATE}/s to one path expected): a retry loop? Most: ${most}`);
    if (liveTooLong) fail(`the view says Live while no watch can run: ${liveTooLong}`);
    let recovered = null; let last = null;
    for (let t = 2; t <= RECOVER_WITHIN; t += 2) { await sleep(2000); last = await state(); if (healthy(last)) { recovered = t; break; } }
    if (recovered === null) fail(`not back to Live within ${RECOVER_WITHIN} s after the fault ended: ${JSON.stringify(last)}`);
    done.push({ label, requests: during.length, rate: Number(rate.toFixed(1)), recovered });
  }
  // Refusals are explained and wait for the user: 401 says signed out and offers Retry, 403 on pods
  // says permission and offers Try again; each comes back once the server accepts again and the
  // button is pressed, and neither retries on its own in a loop meanwhile.
  for (const [label, query, words, buttonText] of [
    ['401 Unauthorized, watches dropped', 'status=401&for=60s', /signed out/i, /^Retry$/],
    ['403 Forbidden on pods, watches dropped', 'status=403&resource=pods&for=60s', /permission/i, /^Try again$/],
  ]) {
    const fail = text => failures.push(`[faults] ${label}: ${text}`);
    await fault('clear=1'); await sleep(1000);
    const before = await lastSeq();
    await fault(query); await fault('drop=1');
    let shown = null;
    for (let t = 2; t <= 12 && !shown; t += 2) { await sleep(2000); const s = await state(); const text = `${s.notice} ${await page.eval(`document.querySelector('#main')?.innerText || ''`)}`; if (words.test(text)) shown = s; }
    const during = await requestsAfter(before);
    if (!shown) fail(`no notice saying ${words} within 12 s: ${JSON.stringify(await state())}`);
    else if (isLive(shown)) fail(`says Live while refused: ${JSON.stringify(shown)}`);
    if (during.length / 12 > MAX_RATE) fail(`${during.length} requests in 12 s while refused`);
    await fault('clear=1');
    const clicked = await page.eval(`(() => { const b = [...document.querySelectorAll('button')].filter(b => b.offsetParent).find(b => ${buttonText}.test(b.innerText.trim())); if (!b) return false; b.click(); return true; })()`);
    if (!clicked) fail(`no ${buttonText} button with the notice`);
    let recovered = null; let last = null;
    for (let t = 2; t <= RECOVER_WITHIN; t += 2) { await sleep(2000); last = await state(); if (healthy(last)) { recovered = t; break; } }
    if (recovered === null) fail(`not back to Live within ${RECOVER_WITHIN} s after ${buttonText}: ${JSON.stringify(last)}`);
    done.push({ label, requests: during.length, rate: Number((during.length / 12).toFixed(1)), recovered });
  }
  await fault('clear=1').catch(() => {});
  return { failures, done };
}
