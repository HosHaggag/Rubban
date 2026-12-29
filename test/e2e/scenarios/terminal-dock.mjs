// The dock's terminals at the edges: a dock wider than the server lets a terminal be, and a paste longer
// than one message of the socket.
import { sleep } from '../cdp.mjs';

const POD = { context: 'fakeapi', namespace: 'ns-02', pod: 'app-2-7c66c444db-00002', container: 'app-2', title: 'app-2' };
const TERMINAL = '#dock .dock-session.terminal:not(.hidden)';

async function run(page) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[terminal-dock] ${text}`);
  const screen = () => page.eval(`document.querySelector('${TERMINAL} .xterm-rows')?.innerText || ''`);
  const status = () => page.eval(`document.querySelector('#dock-status').textContent`);
  const wait = async (re, timeout = 15000) => { const until = Date.now() + timeout; while (Date.now() < until) { if (re.test(await screen())) return true; await sleep(200); } return false; };
  const line = async text => { await page.focus(`${TERMINAL} .xterm-helper-textarea`); await page.send('Input.insertText', { text }); await page.press('Enter'); };

  await page.eval(`(async () => { const { hooks } = await import('/kit.js'); hooks.openTerminal(${JSON.stringify(POD)}); })()`);
  if (!await wait(/\/ # /)) { fail(`no prompt; the status says "${await status()}"`); return { failures, done }; }

  // 5,120 px hold about 700 columns; the server takes 500.
  const seen = { status: await status(), rows: await page.eval(`document.querySelectorAll('${TERMINAL} .xterm-rows > div').length`) };
  await line('stty size');
  await wait(/stty size\s*\n\d+ \d+/);
  const size = /stty size\s*\n(\d+ \d+)/.exec(await screen())?.[1];
  if (/Invalid/.test(seen.status)) fail(`the status says "${seen.status}"`);
  if (size !== `${seen.rows} 500`) fail(`the pod has a terminal of ${size} (rows, columns) and the dock shows ${seen.rows} rows`);
  else done.push(`a dock of 5,120 px: ${size}`);

  // A manifest or a certificate bundle: 70 KB in one paste.
  await page.eval(`(() => { const input = document.querySelector('${TERMINAL} .xterm-helper-textarea'); input.focus(); const data = new DataTransfer(); data.setData('text/plain', 'echo ' + 'x'.repeat(70000) + ' end-of-paste'); input.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })); })()`);
  await line('');
  if (!await wait(/end-of-paste\s*\n\/ # /, 30000)) fail(`a paste of 70 KB did not reach the shell; the status says "${await status()}"`);
  else {
    await line('echo still $HOSTNAME');
    if (await wait(new RegExp(`still ${POD.pod}`))) done.push('a paste of 70 KB'); else fail(`the shell does not answer after a paste of 70 KB; the status says "${await status()}"`);
  }
  return { failures, done };
}

export const scenarios = [{ name: 'terminal-dock', launch: { width: 5120, height: 1440 }, run }];
