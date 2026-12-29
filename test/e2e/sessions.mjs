// Pod terminals and port forwards end to end: kubectl exec and port-forward against the fake API
// server's WebSocket exec and SPDY-over-WebSocket port-forward (internal/live/livetest/exec.go and
// portforward.go).
// - A pod shell from a row's menu: the prompt comes, a typed command's output shows, the terminal
//   size reaches the pod, and `exit 7` ends the session with that code.
// - A port forward from a row's menu: a request through its local port reaches the pod; when the
//   fake drops every session (as a lost node would), the forward comes back by itself on the same
//   local port and answers again.
import { sleep } from './cdp.mjs';

const POD = 'app-2-7c66c444db-00002';

export async function smokeSessions(page, { apiUrl, url, token } = {}) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[sessions] ${text}`);
  const api = (path, init = {}) => fetch(`${url}${path}`, { ...init, headers: { 'X-Rubban-Token': token, 'Content-Type': 'application/json', ...(init.headers || {}) } });
  const go = async (js, what) => {
    const ok = await page.eval(`(() => { const e = ${js}; if (!e) return false; e.setAttribute('data-x', 'go'); return true; })()`);
    if (!ok) throw new Error(`no ${what}`);
    await page.click('[data-x=go]'); await page.eval(`document.querySelector('[data-x=go]')?.removeAttribute('data-x')`);
  };
  const openPodMenu = async () => {
    await page.eval(`document.activeElement?.blur()`); // the terminal keeps Ctrl+K for itself
    await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'Pods'); await sleep(300); await page.press('Enter');
    await sleep(2500);
    const filter = await page.eval(`!!document.querySelector('#main input[type=search], #main .table-filter input')`);
    if (filter) await page.type('#main input[type=search], #main .table-filter input', POD, { clear: true });
    await page.waitForFunction(`[...document.querySelectorAll('#main tbody tr')].some(r => r.innerText.includes(${JSON.stringify(POD)}))`, { timeout: 15000 });
    await go(`[...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.includes(${JSON.stringify(POD)}))?.querySelector('button.row-menu')`, `row menu for ${POD}`);
    await sleep(400);
  };
  const menuItem = label => go(`[...document.querySelectorAll('.menu-item')].find(e => e.innerText.replace(/\\s+/g, ' ').trim().endsWith(${JSON.stringify(label)}))`, `menu item ${label}`);
  const screen = () => page.eval(`[...document.querySelectorAll('.dock-session.terminal')].filter(e => e.offsetParent).map(e => e.querySelector('.xterm-rows')?.innerText || '').join('\\n')`);
  const waitScreen = async (re, what, timeout = 15000) => {
    const until = Date.now() + timeout;
    while (Date.now() < until) { if (re.test(await screen())) return true; await sleep(300); }
    fail(`${what}: the terminal shows ${JSON.stringify((await screen()).replace(/\s+/g, ' ').slice(-200))}`);
    return false;
  };
  const typeLine = async text => {
    await page.focus('.dock-session.terminal .xterm-helper-textarea');
    await page.send('Input.insertText', { text });
    await page.press('Enter');
  };

  // ---- Terminal ----
  try {
    await openPodMenu();
    await menuItem(`Shell · ${POD.split('-').slice(0, 2).join('-')}`);
    if (await waitScreen(/\/ # /, 'the shell prompt')) {
      done.push('prompt');
      await typeLine('echo hello-from $HOSTNAME in $POD_NAMESPACE');
      if (await waitScreen(new RegExp(`hello-from ${POD} in ns-\\d+`), 'echo')) done.push('command output');
      await typeLine('stty size');
      await waitScreen(/stty size\s*\n\d+ \d+\s*\n\/ # /, 'stty size and the next prompt');
      const [, rows, cols] = /stty size\s*\n(\d+) (\d+)/.exec(await screen()) || [];
      if (rows && !(rows === '24' && cols === '80')) done.push(`terminal size ${rows}x${cols}`);
      else if (rows) fail(`the pod sees the default 24x80, not the dock's size: no resize reached it`);
      await typeLine('exit 7');
      const until = Date.now() + 15000; let status = '';
      while (Date.now() < until) {
        status = await page.eval(`document.querySelector('#dock')?.innerText.replace(/\\s+/g, ' ') || ''`);
        if (/Exited \(7\)/.test(status)) break;
        await sleep(300);
      }
      if (/Exited \(7\)/.test(status)) done.push('exit code 7'); else fail(`after "exit 7" the dock says ${JSON.stringify(status.slice(0, 400))}`);
    }
  } catch (error) { fail(`terminal: ${error.message}`); }
  await page.press('Escape'); await sleep(300);

  // ---- Port forward ----
  let forward = null;
  try {
    const before = new Set(((await (await api('api/forwards')).json()).items || []).map(f => f.id));
    await openPodMenu();
    await menuItem('Port forward');
    await page.waitFor('#action-dialog[open]');
    await page.eval(`(() => { const s = document.querySelector('#action-dialog[open] select[name=open]'); if (s) { s.value = ''; s.dispatchEvent(new Event('change', { bubbles: true })); } })()`);
    await go(`document.querySelector('#action-dialog[open] button[type=submit]')`, 'Start forwarding');
    const until = Date.now() + 20000;
    while (Date.now() < until && !forward) {
      const items = (await (await api('api/forwards')).json()).items || [];
      forward = items.find(f => !before.has(f.id) && f.name === POD && f.status === 'ready' && f.localPort) || null;
      if (!forward) await sleep(500);
    }
    if (!forward) throw new Error('the forward did not become ready within 20 s');
    const said = `Forwarding localhost:${forward.localPort} → ${POD}:8080`;
    await page.waitForFunction(`document.querySelector('#action-dialog .output')?.textContent === ${JSON.stringify(said)}`, { timeout: 5000 }).then(() => done.push('the dialog names the port'), () => fail(`the Port forward dialog does not say "${said}"`));
    const through = async label => {
      const res = await fetch(`http://127.0.0.1:${forward.localPort}/${label}`, { signal: AbortSignal.timeout(5000) });
      return res.text();
    };
    const first = await through('first');
    if (first.includes(`fakeapi ${forward.namespace}/${POD}:8080 GET /first`)) done.push(`fetch through 127.0.0.1:${forward.localPort}`);
    else fail(`a request through the forward answered ${JSON.stringify(first.slice(0, 120))}`);

    const cut = await fetch(`${apiUrl}/_fakeapi/faults?sessions=1`, { method: 'POST' });
    if (!cut.ok) throw new Error(`the sessions fault answered HTTP ${cut.status}`);
    const back = Date.now() + 30000; let again = null;
    while (Date.now() < back) {
      await sleep(1000);
      const now = ((await (await api('api/forwards')).json()).items || []).find(f => f.id === forward.id);
      if (now && now.restarts > forward.restarts && now.status === 'ready') { again = now; break; }
    }
    if (!again) fail('after the connection to the pod dropped, the forward did not come back within 30 s');
    else if (again.localPort !== forward.localPort) fail(`the forward came back on port ${again.localPort}, not ${forward.localPort}`);
    else {
      const second = await through('second').catch(error => `error: ${error.message}`);
      if (second.includes('GET /second')) done.push(`back on ${again.localPort} after the drop (${again.restarts} restart)`);
      else fail(`after coming back the forward answered ${JSON.stringify(second.slice(0, 120))}`);
    }
  } catch (error) { fail(`port forward: ${error.message}`); }
  if (forward) await api(`api/forwards/${encodeURIComponent(forward.id)}`, { method: 'DELETE' }).catch(() => {});
  for (const p of page.problems().exceptions) fail(`exception ${p.text.split('\n')[0]}`);
  return { failures, done };
}
