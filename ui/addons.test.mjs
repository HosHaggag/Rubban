// The catalog's row actions go to the cluster of the object they are on, whatever tab is in front, and a
// save changes the lists of its own cluster only.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state, hooks } = await import('./kit.js');
const { addonItems, addAddon, removeAddon, setupAddons } = await import('./addons.js');

const caches = { prod: { discovery: [] }, staging: { discovery: [] } };
setupAddons({ cacheOf: context => caches[context], drawSidebar() {}, openGroup() {} });
state.addonCatalog = [{ id: 'cert-manager', name: 'cert-manager', category: '', summary: '', icon: 'access', page: '', looksFor: [], consoles: [], resources: [], actions: [
  { id: 'renew', label: 'Renew now', resource: 'certificates.cert-manager.io', when: '', done: 'Renewal requested.', danger: false, help: 'Issue it again.' }] }];
state.context = 'staging';
const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const sent = path => browser.requests.filter(request => request.path === path || String(request.url || '').includes(path));

test('Renew now is on a Certificate only, and asks the cluster of the Certificate', { timeout: 5000 }, async () => {
  assert.deepEqual(addonItems('pods', { metadata: { name: 'web' } }), []);
  const [item, ...others] = addonItems('certificates.cert-manager.io', { metadata: { name: 'shop', namespace: 'certs' } }, 'prod');
  assert.deepEqual([item.label, item.title, item.danger, item.addon, others.length], ['Renew now', 'Issue it again.', false, 'cert-manager', 0]);
  browser.requests.length = 0;
  await item.action(); await tick();
  const [request] = sent('/api/addons/action');
  assert.deepEqual(request.body, { context: 'prod', addon: 'cert-manager', action: 'renew', name: 'shop', namespace: 'certs' });
});

test('a kind of the whole cluster is named without a namespace', { timeout: 5000 }, async () => {
  browser.requests.length = 0;
  await addonItems('certificates.cert-manager.io', { metadata: { name: 'shop' } })[0].action();
  assert.deepEqual(sent('/api/addons/action')[0].body, { context: 'staging', addon: 'cert-manager', action: 'renew', name: 'shop' });
});

test('Add and Remove for a cluster that is not in front change its lists alone', { timeout: 5000 }, async () => {
  state.preferences = { addonsByContext: { prod: { added: ['loki'] }, staging: { added: ['grafana'] } } };
  browser.respondWith?.(() => state.preferences);
  browser.requests.length = 0;
  await addAddon('prod', 'cert-manager');
  assert.deepEqual(sent('/api/preferences/merge')[0].body.changes, [{ path: ['addonsByContext', 'prod', 'added'], value: ['loki', 'cert-manager'] }]);
  state.preferences = { addonsByContext: { prod: { added: ['loki', 'cert-manager'] } } };
  browser.requests.length = 0;
  await removeAddon('prod', 'cert-manager');
  assert.deepEqual(sent('/api/preferences/merge')[0].body.changes, [
    { path: ['addonsByContext', 'prod', 'added'], value: ['loki'] }, { path: ['addonsByContext', 'prod', 'removed'], value: ['cert-manager'] }]);
  assert.equal(typeof hooks.addonItems, 'function');
});
