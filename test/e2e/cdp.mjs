// Zero-dependency headless browser driver over the Chrome DevTools Protocol (Node 22+, built-in
// WebSocket). Opens only localhost. Used by the end-to-end tests in this folder; see README.md.
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync, readdirSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));

export const BROWSER_HELP = `No browser found for the end-to-end tests. Either set RUBBAN_E2E_BROWSER to a Chrome, Chromium or Edge executable, or download Chrome for Testing's headless shell into this folder (nothing is installed system-wide):

  npx @puppeteer/browsers install chrome-headless-shell@stable --path test/e2e/.browsers
`;

export function findBrowser() {
  if (process.env.RUBBAN_E2E_BROWSER) return process.env.RUBBAN_E2E_BROWSER;
  const root = join(HERE, '.browsers', 'chrome-headless-shell');
  if (existsSync(root)) {
    for (const version of readdirSync(root).sort().reverse()) {
      for (const platform of readdirSync(join(root, version))) {
        for (const name of ['chrome-headless-shell', 'chrome-headless-shell.exe']) {
          const candidate = join(root, version, platform, name);
          if (existsSync(candidate)) return candidate;
        }
      }
    }
  }
  throw new Error(BROWSER_HELP);
}

// Only localhost may be opened: the renderer must never reach the internet, and
// the tools must never be pointed at anything but our own servers.
function assertLocal(url) {
  if (url.startsWith('about:') || url.startsWith('data:')) return;
  const u = new URL(url);
  if (!['127.0.0.1', 'localhost', '[::1]'].includes(u.hostname)) {
    throw new Error(`refusing to open ${url}: only localhost is allowed`);
  }
}

class Conn {
  constructor(ws) {
    this.ws = ws; this.id = 0; this.pending = new Map(); this.handlers = new Map();
    ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(typeof ev.data === 'string' ? ev.data : Buffer.from(ev.data).toString());
      if (msg.id && this.pending.has(msg.id)) {
        const { resolve, reject, method } = this.pending.get(msg.id);
        this.pending.delete(msg.id);
        if (msg.error) reject(new Error(`${method}: ${msg.error.message}`)); else resolve(msg.result);
      } else if (msg.method) {
        const key = (msg.sessionId || '') + '|' + msg.method;
        for (const h of this.handlers.get(key) || []) h(msg.params);
      }
    });
  }
  send(method, params = {}, sessionId) {
    const id = ++this.id;
    const payload = { id, method, params };
    if (sessionId) payload.sessionId = sessionId;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject, method });
      this.ws.send(JSON.stringify(payload));
    });
  }
  on(sessionId, method, fn) {
    const key = (sessionId || '') + '|' + method;
    if (!this.handlers.has(key)) this.handlers.set(key, []);
    this.handlers.get(key).push(fn);
  }
}

const KEYS = {
  Enter: [13, 'Enter', '\r'], Escape: [27, 'Escape'], Tab: [9, 'Tab'], Backspace: [8, 'Backspace'],
  Delete: [46, 'Delete'], Space: [32, 'Space', ' '], ArrowUp: [38, 'ArrowUp'], ArrowDown: [40, 'ArrowDown'],
  ArrowLeft: [37, 'ArrowLeft'], ArrowRight: [39, 'ArrowRight'], Home: [36, 'Home'], End: [35, 'End'],
  PageUp: [33, 'PageUp'], PageDown: [34, 'PageDown'],
  F1: [112, 'F1'], F2: [113, 'F2'], F5: [116, 'F5'], F10: [121, 'F10'], ContextMenu: [93, 'ContextMenu'],
};
const MODS = { Alt: 1, Control: 2, Ctrl: 2, Meta: 4, Shift: 8 };

class Page {
  constructor(browser, sessionId, targetId) {
    this.b = browser; this.c = browser.conn; this.s = sessionId; this.targetId = targetId;
    this.console = []; this.exceptions = []; this.failed = []; this.requests = new Map();
  }
  send(m, p) { return this.c.send(m, p, this.s); }
  async init() {
    const c = this.c, s = this.s;
    c.on(s, 'Runtime.consoleAPICalled', (p) => {
      if (p.type === 'error' || p.type === 'assert') {
        this.console.push({ type: p.type, text: p.args.map((a) => a.value ?? a.description ?? '').join(' ') });
      }
    });
    c.on(s, 'Log.entryAdded', (p) => {
      if (p.entry.level === 'error') this.console.push({ type: 'log', text: p.entry.text, url: p.entry.url });
    });
    c.on(s, 'Runtime.exceptionThrown', (p) => {
      const d = p.exceptionDetails;
      this.exceptions.push({ text: (d.exception && d.exception.description) || d.text, url: d.url, line: d.lineNumber });
    });
    c.on(s, 'Network.requestWillBeSent', (p) => this.requests.set(p.requestId, { url: p.request.url, method: p.request.method }));
    c.on(s, 'Network.responseReceived', (p) => {
      if (p.response.status >= 400) {
        const r = this.requests.get(p.requestId) || {};
        this.failed.push({ url: p.response.url, method: r.method, status: p.response.status });
      }
    });
    c.on(s, 'Network.webSocketCreated', (p) => this.requests.set('ws:' + p.requestId, { url: p.url, method: 'WS' }));
    c.on(s, 'Network.webSocketFrameError', (p) => {
      const r = this.requests.get('ws:' + p.requestId) || {};
      this.failed.push({ url: r.url, method: 'WS', error: p.errorMessage });
    });
    c.on(s, 'Network.loadingFailed', (p) => {
      if (p.canceled) return; // aborted fetches and closed streams are normal
      const r = this.requests.get(p.requestId) || {};
      this.failed.push({ url: r.url, method: r.method, error: p.errorText });
    });
    await Promise.all([this.send('Page.enable'), this.send('Runtime.enable'), this.send('Log.enable'), this.send('Network.enable')]);
    await this.send('Emulation.setDeviceMetricsOverride', { width: this.b.width, height: this.b.height, deviceScaleFactor: 1, mobile: false });
    if (this.b.theme) await this.setTheme(this.b.theme);
  }
  // prefers-color-scheme emulation (the app may also keep its own theme setting).
  setTheme(theme) {
    return this.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: theme }] });
  }
  problems() { return { console: this.console, exceptions: this.exceptions, failed: this.failed }; }
  problemCount() { return this.console.length + this.exceptions.length + this.failed.length; }
  clearProblems() { this.console = []; this.exceptions = []; this.failed = []; }
  async goto(url, { timeout = 15000 } = {}) {
    assertLocal(url);
    const loaded = new Promise((res) => this.c.on(this.s, 'Page.loadEventFired', res));
    const r = await this.send('Page.navigate', { url });
    if (r.errorText) throw new Error(`goto ${url}: ${r.errorText}`);
    await Promise.race([loaded, sleep(timeout).then(() => { throw new Error(`goto ${url}: no load event in ${timeout}ms`); })]);
  }
  async eval(expr, { awaitPromise = true } = {}) {
    const src = typeof expr === 'function' ? `(${expr})()` : expr;
    const r = await this.send('Runtime.evaluate', { expression: src, awaitPromise, returnByValue: true, userGesture: true });
    if (r.exceptionDetails) {
      throw new Error('eval: ' + ((r.exceptionDetails.exception && r.exceptionDetails.exception.description) || r.exceptionDetails.text));
    }
    return r.result.value;
  }
  // Waits until the selector matches a visible element (or any element with {visible:false}).
  async waitFor(sel, { timeout = 10000, visible = true } = {}) {
    const deadline = Date.now() + timeout;
    const js = `(() => { const e = document.querySelector(${JSON.stringify(sel)}); if (!e) return false;
      if (!${visible}) return true; const r = e.getBoundingClientRect(); const cs = getComputedStyle(e);
      return r.width > 0 && r.height > 0 && cs.visibility !== 'hidden'; })()`;
    for (;;) {
      if (await this.eval(js)) return true;
      if (Date.now() > deadline) throw new Error(`waitFor ${sel}: not found in ${timeout}ms`);
      await sleep(100);
    }
  }
  async waitForFunction(js, { timeout = 10000 } = {}) {
    const deadline = Date.now() + timeout;
    for (;;) {
      const v = await this.eval(js);
      if (v) return v;
      if (Date.now() > deadline) throw new Error(`waitForFunction: false after ${timeout}ms: ${js.slice(0, 80)}`);
      await sleep(100);
    }
  }
  async count(sel) { return this.eval(`document.querySelectorAll(${JSON.stringify(sel)}).length`); }
  async text(sel) { return this.eval(`(document.querySelector(${JSON.stringify(sel)}) || {}).innerText ?? null`); }
  async center(sel) {
    const r = await this.eval(`(() => { const e = document.querySelector(${JSON.stringify(sel)}); if (!e) return null;
      e.scrollIntoView({ block: 'center', inline: 'center' }); const r = e.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2, w: r.width, h: r.height }; })()`);
    if (!r) throw new Error(`no element for ${sel}`);
    if (!r.w || !r.h) throw new Error(`element ${sel} has no size (hidden?)`);
    return r;
  }
  // Real mouse click at the element's centre (fires pointer, mouse and click events).
  async click(sel, { button = 'left', clickCount = 1, modifiers = 0 } = {}) {
    await this.waitFor(sel);
    const { x, y } = await this.center(sel);
    await this.mouse(x, y, { button, clickCount, modifiers });
  }
  async mouse(x, y, { button = 'left', clickCount = 1, modifiers = 0 } = {}) {
    await this.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, modifiers });
    await this.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button, clickCount, modifiers });
    await this.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button, clickCount, modifiers });
  }
  async hover(sel) { const { x, y } = await this.center(sel); await this.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y }); }
  async focus(sel) { await this.eval(`document.querySelector(${JSON.stringify(sel)}).focus()`); }
  // Focuses sel (if given) and types text one key at a time (keydown/keypress/input/keyup).
  async type(sel, text, { clear = false } = {}) {
    if (sel) { await this.waitFor(sel); await this.focus(sel); }
    if (clear) await this.eval(`(() => { const e = document.activeElement; if (e && 'value' in e) { e.value = ''; e.dispatchEvent(new Event('input', { bubbles: true })); } })()`);
    for (const ch of text) {
      if (ch === '\n') { await this.press('Enter'); continue; }
      await this.send('Input.dispatchKeyEvent', { type: 'keyDown', key: ch, text: ch, unmodifiedText: ch });
      await this.send('Input.dispatchKeyEvent', { type: 'keyUp', key: ch });
    }
  }
  // press('Escape'), press('Control+K'), press('Shift+Tab'), press('?'), press('Meta+Enter')
  async press(combo) {
    const parts = combo === '+' ? ['+'] : combo.split('+').filter(Boolean);
    const keyName = parts.pop();
    let modifiers = 0;
    for (const m of parts) { if (!(m in MODS)) throw new Error(`unknown modifier ${m}`); modifiers |= MODS[m]; }
    let code, key, text;
    if (KEYS[keyName]) { [code, key, text] = KEYS[keyName]; if (keyName === 'Space') key = ' '; }
    else if (keyName.length === 1) {
      key = keyName; text = keyName;
      const up = keyName.toUpperCase();
      code = /[A-Z0-9]/.test(up) ? up.charCodeAt(0) : 0;
      if (modifiers & MODS.Shift && /[a-z]/.test(keyName)) key = text = up;
    } else throw new Error(`unknown key ${keyName}`);
    const codeName = keyName.length === 1 && /[a-z]/i.test(keyName) ? 'Key' + keyName.toUpperCase()
      : keyName.length === 1 && /[0-9]/.test(keyName) ? 'Digit' + keyName : (KEYS[keyName] ? keyName : undefined);
    const withText = text && !(modifiers & (MODS.Control | MODS.Meta | MODS.Alt));
    const base = { key, code: codeName, windowsVirtualKeyCode: code, nativeVirtualKeyCode: code, modifiers };
    await this.send('Input.dispatchKeyEvent', { type: withText ? 'keyDown' : 'rawKeyDown', ...base, ...(withText ? { text, unmodifiedText: text } : {}) });
    await this.send('Input.dispatchKeyEvent', { type: 'keyUp', ...base });
  }
  async screenshot(path, { fullPage = false } = {}) {
    const r = await this.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: fullPage });
    writeFileSync(path, Buffer.from(r.data, 'base64'));
    return path;
  }
  async close() { await this.c.send('Target.closeTarget', { targetId: this.targetId }); }
}

class Browser {
  constructor(proc, conn, dir, opts) { this.proc = proc; this.conn = conn; this.dir = dir; Object.assign(this, opts); }
  async newPage() {
    const { targetId } = await this.conn.send('Target.createTarget', { url: 'about:blank' });
    const { sessionId } = await this.conn.send('Target.attachToTarget', { targetId, flatten: true });
    const p = new Page(this, sessionId, targetId);
    await p.init();
    return p;
  }
  async close() {
    // A browser that is gone before it answers never does: its connection closing is the answer then.
    const { ws } = this.conn;
    const gone = ws.readyState === WebSocket.OPEN ? new Promise((res) => ws.addEventListener('close', res, { once: true })) : null;
    try { await Promise.race([this.conn.send('Browser.close'), gone]); } catch { /* already gone */ }
    try { ws.close(); } catch { /* ignore */ }
    await new Promise((res) => { if (this.proc.exitCode !== null) res(); else { this.proc.once('exit', res); setTimeout(() => { try { this.proc.kill('SIGKILL'); } catch { /* gone */ } res(); }, 3000); } });
    try { rmSync(this.dir, { recursive: true, force: true }); } catch { /* ignore */ }
  }
}

export async function launch({ width = 1440, height = 900, theme, browser = findBrowser(), args = [] } = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'cdp-profile-'));
  const proc = spawn(browser, [
    '--headless', '--no-sandbox', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--disable-extensions', '--disable-background-networking', '--disable-sync', '--disable-component-update',
    '--remote-debugging-port=0', `--user-data-dir=${dir}`, `--window-size=${width},${height}`, ...args, 'about:blank',
  ], { stdio: ['ignore', 'ignore', 'pipe'] });
  const wsUrl = await new Promise((resolve, reject) => {
    let buf = '';
    const t = setTimeout(() => reject(new Error('browser did not print a DevTools URL in 15s:\n' + buf)), 15000);
    proc.stderr.on('data', (d) => {
      buf += d;
      const m = buf.match(/DevTools listening on (ws:\/\/\S+)/);
      if (m) { clearTimeout(t); resolve(m[1]); }
    });
    proc.once('exit', (code) => { clearTimeout(t); reject(new Error(`browser exited ${code}:\n${buf}`)); });
  });
  proc.stderr.resume();
  // Never leave a browser behind: if this process ends or is killed, the browser goes with it.
  const reap = () => { try { proc.kill('SIGKILL'); } catch { /* gone */ } try { rmSync(dir, { recursive: true, force: true }); } catch { /* ignore */ } };
  process.once('exit', reap);
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.once(sig, () => { reap(); process.exit(130); });
  const ws = new WebSocket(wsUrl);
  await new Promise((res, rej) => { ws.addEventListener('open', res, { once: true }); ws.addEventListener('error', rej, { once: true }); });
  return new Browser(proc, new Conn(ws), dir, { width, height, theme });
}

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
