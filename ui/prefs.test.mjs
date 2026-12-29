import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state } = await import('./kit.js');
const { loadPreferences, savePreferences } = await import('./prefs.js');
const { saveCluster, toggleFavoriteName } = await import('./clusterui.js');

// The server's side of /api/preferences: file is what is saved, written by any window.
let file = {};
function serve(request) {
  if (request.path === '/api/preferences' && request.method === 'GET') return structuredClone(file);
  if (request.path !== '/api/preferences/merge' || request.method !== 'POST') throw new Error(`unexpected ${request.method} ${request.path}`);
  for (const { path, value } of request.body.changes) {
    let at = file;
    for (const key of path.slice(0, -1)) at = at[key] ||= {};
    if (value === null) delete at[path.at(-1)]; else at[path.at(-1)] = value;
  }
  return structuredClone(file);
}
const reset = (saved, seen = structuredClone(saved)) => { file = saved; state.preferences = seen; browser.requests.length = 0; browser.respondWith(serve); };
const changes = () => browser.writes().map(request => request.body.changes);

test('a save names only what it changes and takes over what the server answers', async () => {
  reset({ theme: 'light', addonsByContext: { prod: { added: ['argocd'] } } }, { theme: 'light' }); // the add-on was added in another window
  assert.deepEqual(await savePreferences([{ path: ['theme'], value: 'dark' }]), { theme: 'dark', addonsByContext: { prod: { added: ['argocd'] } } });
  assert.deepEqual(changes(), [[{ path: ['theme'], value: 'dark' }]]);
  assert.deepEqual(state.preferences, file);
});

test('saves run one after the other, so an older answer never replaces a newer one', async () => {
  reset({});
  let release; const slow = new Promise(resolve => { release = resolve; });
  browser.respondWith(request => { const answer = serve(request); return browser.writes().length === 1 ? slow.then(() => answer) : answer; });
  const first = savePreferences([{ path: ['theme'], value: 'dark' }]);
  const second = savePreferences([{ path: ['tourCompletedVersion'], value: '0.15' }]);
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.equal(browser.writes().length, 1, 'the second waits for the first');
  release(); await first; await second;
  assert.deepEqual(state.preferences, { theme: 'dark', tourCompletedVersion: '0.15' });
});

test('a save that fails says so, changes nothing here and does not hold up the next one', async () => {
  reset({ theme: 'light' });
  browser.respondWith(() => { throw new Error('Failed to fetch'); });
  await assert.rejects(savePreferences([{ path: ['theme'], value: 'dark' }]), /Failed to fetch/);
  assert.deepEqual(state.preferences, { theme: 'light' });
  browser.respondWith(serve);
  await savePreferences([{ path: ['theme'], value: 'dark' }]);
  assert.equal(state.preferences.theme, 'dark');
});

test('a pin is added to what is pinned now, also elsewhere, and two quick ones both stay', async () => {
  reset({ favoriteContexts: ['prod', 'dev'] }, { favoriteContexts: ['prod'] }); // dev was pinned in another window
  const pinned = await Promise.all([toggleFavoriteName('staging'), toggleFavoriteName('test')]);
  assert.deepEqual(pinned, [true, true]);
  assert.deepEqual(file.favoriteContexts, ['prod', 'dev', 'staging', 'test']);
  assert.equal(await toggleFavoriteName('prod'), false);
  assert.deepEqual(file.favoriteContexts, ['dev', 'staging', 'test']);
});

test('when the first read of the preferences failed, a pin keeps the others and everything else', async () => {
  reset({ favoriteContexts: ['prod'], clusters: { prod: { env: 'production' } } }, {});
  await toggleFavoriteName('staging');
  assert.deepEqual(file, { favoriteContexts: ['prod', 'staging'], clusters: { prod: { env: 'production' } } });
  // A file the server cannot read as JSON: the change is sent all the same, and starts a new one.
  reset({}, {});
  browser.respondWith(request => { if (request.method === 'GET') throw new Error('Independent preferences could not be read'); return serve(request); });
  await toggleFavoriteName('prod');
  assert.deepEqual(file, { favoriteContexts: ['prod'] });
});

test('a cluster\'s label, colour, icon and environment are saved one by one', async () => {
  reset({ clusters: { prod: { label: 'Shop', env: 'production' } } });
  await saveCluster('prod', { color: '#112233' });
  await saveCluster('prod', { label: '' });
  await saveCluster('prod', { env: '' });
  assert.deepEqual(changes(), [[{ path: ['clusters', 'prod', 'color'], value: '#112233' }], [{ path: ['clusters', 'prod', 'label'], value: null }], [{ path: ['clusters', 'prod', 'env'], value: '' }]], 'an empty label is the default again, an empty environment means Not set');
  assert.deepEqual(file.clusters.prod, { env: '', color: '#112233' });
});

test('loadPreferences reads them again', async () => {
  reset({ theme: 'dark' }, {});
  assert.deepEqual(await loadPreferences(), { theme: 'dark' });
  assert.deepEqual(state.preferences, { theme: 'dark' });
});

// Source contract: PUT replaces the whole file with what one window holds, so nothing in the page sends it.
test('only prefs.js reads and saves the preferences, and never as a whole', () => {
  const users = [];
  for (const file of readdirSync(new URL('.', import.meta.url)).filter(name => name.endsWith('.js'))) {
    const source = readFileSync(new URL(file, import.meta.url), 'utf8');
    for (const [, before, method] of source.matchAll(/(\w*)\(\s*['"`]\/api\/preferences(\/merge)?['"`]/g)) users.push(`${file}: ${before} ${method || ''}`.trim());
    assert.doesNotMatch(source, /\/api\/preferences['"`]\s*,\s*\{[^}]*method/, `${file} sends the preferences itself`);
  }
  assert.deepEqual(users, ['prefs.js: get', 'prefs.js: post /merge']);
});
