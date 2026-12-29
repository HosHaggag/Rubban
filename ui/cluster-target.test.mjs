// Wrong-cluster checks: an action sends its request to the cluster of the thing it acts on, and the
// production guard asks about that cluster, whatever tab is in front when the user confirms.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state, hooks } = await import('./kit.js');
const ops = await import('./ops.js');
const helm = await import('./helm.js');
const argo = await import('./argocd.js');

const ENV = { prod: 'production', staging: 'staging' };
hooks.clusterEnv = context => ENV[context || state.context] || '';
const tick = () => new Promise(resolve => setTimeout(resolve, 0));
function reset(front) { state.context = front; browser.requests.length = 0; for (const dialog of browser.openDialogs()) dialog.close(); }

test('deleting a production object asks the guard while a staging tab is in front', async () => {
  reset('staging');
  const done = ops.deleteResource({ context: 'prod', namespace: 'shop', resource: 'deployments', name: 'payments' });
  await tick();
  assert.equal(browser.openDialogs().length, 1, 'the production guard is shown');
  assert.equal(browser.writes().length, 0, 'nothing is deleted before the guard is answered');
  browser.openDialogs()[0].close();
  await done;
  assert.equal(browser.writes().length, 0, 'closing the guard deletes nothing');
});

test('deleting a staging object does not ask while a production tab is in front, and goes to staging', { timeout: 2000 }, async () => {
  reset('prod');
  await ops.deleteResource({ context: 'staging', namespace: 'shop', resource: 'deployments', name: 'payments' });
  assert.equal(browser.openDialogs().length, 0);
  assert.deepEqual(browser.writes().map(request => [request.path, request.body.context]), [['/api/delete', 'staging']]);
});

test('evicting a production pod asks the guard while a staging tab is in front', async () => {
  reset('staging');
  const done = ops.evict({ context: 'prod', namespace: 'shop', resource: 'pods', name: 'payments-1' });
  await tick();
  assert.equal(browser.openDialogs().length, 1);
  browser.openDialogs()[0].close();
  await done;
  assert.equal(browser.writes().length, 0);
});

test('a bulk delete keeps its cluster when the tab in front changes half way', async () => {
  reset('staging');
  const items = ['a', 'b', 'c'].map(name => ({ metadata: { name, namespace: 'shop' } }));
  browser.respondWith(request => { if (request.path === '/api/delete') state.context = 'prod'; return {}; });
  await ops.deleteMany('configmaps', items, () => {});
  browser.respondWith(() => ({}));
  assert.deepEqual(browser.writes().map(request => request.body.context), ['staging', 'staging', 'staging']);
});

const menuAction = (menu, label) => menu.find(entry => entry && entry.label === label).action;

test('Edit in a row menu opened on staging names staging after the tab in front moved to production', () => {
  reset('staging');
  const opened = [];
  hooks.showResource = (item, resource, options) => opened.push([resource, item.metadata.name, options.context]);
  const menu = ops.rowMenu('deployments', { metadata: { name: 'payments', namespace: 'shop' } });
  state.context = 'prod';
  menuAction(menu, 'Edit')();
  assert.deepEqual(opened, [['deployments', 'payments', 'staging']], 'showResource then opens nothing in production');
});

test('Edit in an Argo CD application menu opened on staging names staging too', () => {
  reset('staging');
  const opened = [];
  hooks.showResource = (item, resource, options) => opened.push([item.metadata.name, options.context]);
  const menu = argo.appMenu({ metadata: { name: 'shop', namespace: 'argocd' }, spec: {}, status: {} });
  state.context = 'prod';
  menuAction(menu, 'Edit')();
  assert.deepEqual(opened, [['shop', 'staging']]);
});

test('a Helm release menu opened on staging uninstalls on staging after the tab in front moved to production', { timeout: 2000 }, async () => {
  reset('staging');
  const menu = helm.releaseMenu({ name: 'shop', namespace: 'shop', revision: 3 });
  state.context = 'prod';
  await menuAction(menu, 'Uninstall')();
  assert.equal(browser.openDialogs().length, 0, 'no production guard for a staging release');
  assert.deepEqual(browser.writes().map(request => [request.body.action, request.body.context]), [['uninstall', 'staging']]);
});

test('a production Helm release asks the guard before uninstalling while a staging tab is in front', { timeout: 2000 }, async () => {
  reset('staging');
  const done = helm.uninstall({ name: 'shop', namespace: 'shop', context: 'prod' });
  await tick();
  assert.equal(browser.openDialogs().length, 1);
  browser.openDialogs()[0].close();
  await done;
  assert.equal(browser.writes().length, 0);
});

test('what is read for an Upgrade dialog fills that dialog, not the one open when it arrives', { timeout: 2000 }, async t => {
  reset('staging');
  t.after(() => browser.respondWith(() => ({})));
  const answers = {};
  browser.respondWith(request => new Promise(resolve => { (answers[request.query.name || request.path] ||= []).push(resolve); }));
  const field = name => document.querySelector(`#action-dialog [name="${name}"]`);
  helm.upgradeDialog({ name: 'ingress', namespace: 'platform', chart: 'ingress-nginx-4.11.3' });
  helm.upgradeDialog({ name: 'payments', namespace: 'platform', chart: 'payments-api-2.4.0' });
  await tick();
  answers.ingress[0]({ values: 'owner: ingress\n' });
  answers['/api/helm/charts'][0]({ charts: [{ name: 'fake/ingress-nginx', version: '4.12.0' }] });
  await tick();
  assert.equal(field('name').value, 'payments');
  assert.equal(field('values').value, '', 'the values of ingress stay out of the dialog of payments');
  assert.equal(field('version').placeholder, undefined, 'and so does the latest version of its chart');
  answers.payments[0]({ values: 'owner: payments\n' });
  answers['/api/helm/charts'][1]({ charts: [{ name: 'fake/payments-api', version: '2.4.1' }] });
  await tick();
  assert.equal(field('values').value, 'owner: payments\n');
  assert.deepEqual([field('chart').value, field('version').placeholder], ['fake/payments-api', 'Latest (2.4.1)']);
});

test('an Argo CD application menu opened on staging refreshes on staging after the tab in front moved', async () => {
  reset('staging');
  const app = { metadata: { name: 'shop', namespace: 'argocd' }, spec: {}, status: {} };
  const menu = argo.appMenu(app);
  state.context = 'prod';
  await menuAction(menu, 'Refresh')();
  assert.deepEqual(browser.writes().map(request => [request.body.action, request.body.context]), [['refresh', 'staging']]);
});

const applications = () => ['billing', 'checkout', 'search'].map(name => ({ metadata: { name, namespace: 'argocd' }, spec: {}, status: {} }));

test('a bulk refresh of Argo CD applications keeps its cluster when the tab in front changes half way', async t => {
  reset('staging');
  t.after(() => browser.respondWith(() => ({})));
  browser.respondWith(request => { if (request.path === '/api/argocd') state.context = 'prod'; return {}; });
  await argo.refreshApplications(applications(), true);
  assert.deepEqual(browser.writes().map(request => `${request.body.action} ${request.body.name} on ${request.body.context}`),
    ['hard-refresh billing on staging', 'hard-refresh checkout on staging', 'hard-refresh search on staging']);
});

test('the Delete options of several applications opened on staging delete there after the tab in front moved', { timeout: 2000 }, async () => {
  reset('staging');
  const menu = argo.deleteOptions(applications());
  state.context = 'prod';
  await menuAction(menu, 'Delete without cascade')();
  assert.equal(browser.openDialogs().length, 0, 'no production guard for staging applications');
  assert.deepEqual(browser.writes().map(request => `${request.body.action} ${request.body.name} on ${request.body.context}`),
    ['delete billing on staging', 'delete checkout on staging', 'delete search on staging']);
});

// Source contract: every guarded action names the cluster it acts on. confirmAction falls back to the
// tab in front, which is the wrong cluster for anything opened from Problems, Fleet or Ctrl+K.
function calls(source, name) {
  const found = [];
  for (let start = source.indexOf(`${name}(`); start >= 0; start = source.indexOf(`${name}(`, start + 1)) {
    if (/[\w.]/.test(source[start - 1] || '') || /function\s+$/.test(source.slice(Math.max(0, start - 16), start))) continue;
    let depth = 0; let quote = ''; let end = start + name.length;
    for (; end < source.length; end++) {
      const char = source[end];
      if (quote) { if (char === '\\') end++; else if (char === quote) quote = ''; continue; }
      if (char === '\'' || char === '"' || char === '`') quote = char;
      else if (char === '(') depth++;
      else if (char === ')' && --depth === 0) break;
    }
    found.push({ text: source.slice(start, end + 1), line: source.slice(0, start).split('\n').length });
  }
  return found;
}
const sources = readdirSync(new URL('.', import.meta.url)).filter(file => file.endsWith('.js'))
  .map(file => ({ file, source: readFileSync(new URL(file, import.meta.url), 'utf8') }));

test('every confirmAction call names the cluster of what it acts on', () => {
  const missing = [];
  for (const { file, source } of sources) {
    if (file === 'kit.js') continue;
    for (const call of calls(source, 'confirmAction')) if (!/\bcontext\b/.test(call.text)) missing.push(`${file}:${call.line}`);
  }
  assert.deepEqual(missing, []);
});

test('every confirming form names the cluster of what it acts on', () => {
  const missing = [];
  for (const { file, source } of sources) {
    for (const call of calls(source, 'makeForm')) if (/\bconfirm:/.test(call.text) && !/\bcontext(:|\s*[,}])/.test(call.text)) missing.push(`${file}:${call.line}`);
  }
  assert.deepEqual(missing, []);
});

test('Sign in again on an error offers the cluster the server names, not the tab in front (Compare)', async () => {
  reset('prod');
  const { displayError } = await import('./kit.js');
  const signedIn = [];
  hooks.signIn = context => signedIn.push(context);
  const error = Object.assign(new Error('getting credentials: exec: executable gke-gcloud-auth-plugin failed'), { status: 502, code: 'credentials', context: 'staging' });
  const view = displayError(error, 'Could not compare');
  const signIn = [...view.walk()].find(node => node.tagName === 'BUTTON' && [...node.walk(), node].some(part => /Sign in again/.test(part.textContent)));
  assert.ok(signIn, 'the error offers Sign in again');
  signIn.dispatch('click');
  assert.deepEqual(signedIn, ['staging']);
  // Without a context from the server it stays the tab's cluster.
  const plain = displayError(Object.assign(new Error('Unauthorized'), { status: 401 }), '');
  [...plain.walk()].find(node => node.tagName === 'BUTTON' && [...node.walk(), node].some(part => /Sign in again/.test(part.textContent))).dispatch('click');
  assert.deepEqual(signedIn, ['staging', 'prod']);
});

test('Try again asks for what failed: the page, or the details when they say so', async () => {
  const { displayError } = await import('./kit.js');
  const asked = [];
  hooks.render = () => asked.push('page');
  const press = view => [...view.walk()].find(node => node.tagName === 'BUTTON' && [...node.walk()].some(part => part.textContent === 'Try again')).dispatch('click');
  press(displayError(new Error('timed out')));
  press(displayError(new Error('timed out'), '', { retry: () => asked.push('details') }));
  assert.deepEqual(asked, ['page', 'details']);
});
