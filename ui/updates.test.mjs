// The Updates panel and the notice of an installed update, over the bridge the desktop app provides.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const IDLE = { status: 'idle', current: '0.14.1', latest: '', notes: '', progress: 0, error: '', lastCheck: '', disabled: false, result: null };

// The updater lives in the app: its state outlasts the page, its listeners are those of one page.
function desktopApp(start) {
  let value = { ...IDLE, ...start };
  let listeners = [];
  const set = patch => { value = { ...value, ...patch }; for (const listener of listeners) listener(value); };
  const updates = { getState: async () => value, onState: listener => { listeners.push(listener); }, dismiss: async () => set({ result: null }) };
  let loads = 0;
  return {
    set,
    // Loads the page (again): modules and listeners start over, the updater does not.
    async load() {
      listeners = []; globalThis.rubbanDesktop = { updates };
      document.querySelector('#toast-region').replaceChildren();
      const page = await import(`./updates.js?app=${start.name}&load=${++loads}`);
      await page.setupUpdates({ openSettings() {} });
      await tick();
      return page;
    },
  };
}
const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const toasts = () => document.querySelector('#toast-region').children.map(node => node.dataset.message);
const text = node => [...node.walk()].map(child => child.textContent).filter(Boolean).join(' ');

test('an installed update is announced once, not again after every reload', async () => {
  const app = desktopApp({ name: 'installed', current: '0.15.0', result: { ok: true, version: '0.15.0', error: '' } });
  await app.load();
  assert.deepEqual(toasts(), ['Updated to 0.15.0.']);
  await app.load();
  assert.deepEqual(toasts(), [], 'the second page load says nothing');
});

test('why an update could not be installed stays in Settings after the message has gone', async () => {
  const reason = 'README.md could not be moved: it is being used by another process. Nothing was changed.';
  const app = desktopApp({ name: 'failed', result: { ok: false, version: '0.15.0', error: reason } });
  const page = await app.load();
  assert.deepEqual(toasts(), [`The update could not be installed: ${reason}`]);
  const panel = page.updatesPanel(); browser.body.append(panel); await tick();
  assert.ok(text(panel).includes(`The update to 0.15.0 could not be installed: ${reason}`), text(panel));
  app.set({ status: 'ready', latest: '0.15.0', progress: 1 });
  assert.ok(text(panel).includes(reason) && text(panel).includes('Install and restart'), 'and beside the button that tries again');
  panel.remove();
});

test('the updater draws the Updates panel on screen, not one for every visit to Settings', async () => {
  const app = desktopApp({ name: 'visits' });
  const page = await app.load();
  let looked = 0;
  const element = Object.getPrototypeOf(browser.body); const connected = Object.getOwnPropertyDescriptor(element, 'isConnected');
  for (let visit = 0; visit < 20; visit++) { const panel = page.updatesPanel(); browser.body.append(panel); await tick(); if (visit < 19) panel.remove(); }
  Object.defineProperty(element, 'isConnected', { configurable: true, get() { looked++; return connected.get.call(this); } });
  app.set({ status: 'available', latest: '0.15.0' });
  Object.defineProperty(element, 'isConnected', connected);
  assert.equal(looked, 1, 'panels of earlier visits are let go');
  const shown = browser.body.children.at(-1);
  assert.ok(text(shown).includes('0.15.0 available'), text(shown));
  // A page that was built but never shown (Settings opened twice in a row) does not replace the one on screen.
  page.updatesPanel(); await tick();
  app.set({ status: 'ready', progress: 1 });
  assert.ok(text(shown).includes('0.15.0 ready to install'), text(shown));
  shown.remove();
});
