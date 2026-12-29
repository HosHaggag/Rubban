// The Port forward dialog: it answers with the address once the forward is ready, or with what went wrong.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const opened = []; globalThis.window.open = url => opened.push(url);
const { $ } = await import('./kit.js');
const { forwardDialog } = await import('./ops.js');

const textOf = node => node.textContent || node.children.map(textOf).join('');
const service = { context: 'dev', namespace: 'shop', resource: 'services', name: 'db', item: { kind: 'Service', spec: { ports: [{ port: 5432 }] } } };
// Submits the dialog for a forward that has these states, one for each time it is asked about.
async function forward(states, { open = '', close = false } = {}) {
  opened.length = 0; $('#toast-region').replaceChildren();
  let asked = 0;
  browser.respondWith(({ method, path }) => (path !== '/api/forwards' ? {} : method === 'POST' ? { id: 'f1', localPort: 0, remotePort: 5432, status: 'starting' } : { items: [{ id: 'f1', remotePort: 5432, localPort: 0, ...states[Math.min(asked++, states.length - 1)] }] }));
  forwardDialog(service);
  const nodes = () => [...$('#action-content').walk()]; const one = className => nodes().find(node => node.className.split(' ')[0] === className);
  nodes().find(node => node.attributes.name === 'open').value = open;
  nodes().find(node => node.tagName === 'FORM').dispatch('submit');
  if (close) $('#action-dialog').close();
  for (const end = Date.now() + 5000; one('form-status').textContent === 'Working…' && Date.now() < end;) await new Promise(resolve => setTimeout(resolve, 50));
  return { status: one('form-status').textContent, says: one('output').textContent, buttons: nodes().filter(node => node.tagName === 'BUTTON').map(textOf), toasts: $('#toast-region').children.map(node => node.dataset.message) };
}

test('a forward on a random port answers with the port it got', { timeout: 8000 }, async () => {
  const seen = await forward([{ status: 'starting' }, { status: 'ready', localPort: 36267 }]);
  assert.equal(seen.status, 'Completed');
  assert.equal(seen.says, 'Forwarding localhost:36267 → db:5432');
  assert.ok(seen.buttons.includes('Copy address') && seen.buttons.includes('Open in browser'), seen.buttons.join());
  assert.deepEqual([opened, seen.toasts], [[], []]);
});

test('a forward that fails says so in the dialog, also when it was not to be opened', { timeout: 8000 }, async () => {
  const seen = await forward([{ status: 'error', lastError: 'error: no ready pod', retrying: true }]);
  assert.equal(seen.status, 'Failed');
  assert.match(seen.says, /^error: no ready pod\nRubban tries again by itself/);
  assert.ok(!seen.buttons.includes('Copy address'));
});

test('the browser is opened only when asked, and a closed dialog leaves the word to a message', { timeout: 8000 }, async () => {
  const seen = await forward([{ status: 'ready', localPort: 4000 }], { open: 'open', close: true });
  assert.deepEqual(opened, ['http://localhost:4000']);
  assert.deepEqual(seen.toasts, ['Forwarding localhost:4000 → db:5432']);
  assert.deepEqual((await forward([{ status: 'error', error: 'refused' }], { close: true })).toasts, ['db: refused']);
});
