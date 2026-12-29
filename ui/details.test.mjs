// The editors in the details: what they write is worked out from what the cluster has at that moment,
// not from what it had when the details were opened.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state, $, el } = await import('./kit.js');
const { kindOverview } = await import('./details.js');

const textOf = node => node.textContent || node.children.map(textOf).join('');
const settle = async () => { for (let turn = 0; turn < 20; turn++) await new Promise(resolve => setTimeout(resolve, 0)); };
const copy = value => JSON.parse(JSON.stringify(value));
function merge(into, patch) {
  for (const [key, value] of Object.entries(patch)) {
    if (value === null) delete into[key];
    else if (typeof value === 'object' && !Array.isArray(value)) into[key] = merge(into[key] || {}, value);
    else into[key] = value;
  }
  return into;
}

// The details of one object of a cluster that applies merge patches, and refuses one that names an
// older version, as the API server does. `between` runs after every read, for somebody else's write.
let made = 0;
function details(resource, object) {
  state.context = 'dev';
  const cluster = { object: merge(object, { metadata: { uid: `uid-${++made}`, resourceVersion: '1' } }), between: null };
  cluster.write = patch => { merge(cluster.object, patch); cluster.object.metadata.resourceVersion = String(Number(cluster.object.metadata.resourceVersion) + 1); };
  browser.respondWith(({ path, body }) => {
    if (path === '/api/resource') { const answer = copy(cluster.object); cluster.between?.(); return answer; }
    if (path === '/api/secret-data') return { data: copy(cluster.object.data) };
    if (path === '/api/patch') {
      cluster.saving?.();
      const { metadata = {}, ...rest } = copy(body.patch);
      if (metadata.resourceVersion && metadata.resourceVersion !== cluster.object.metadata.resourceVersion) throw Object.assign(new Error('the object has been modified; please apply your changes to the latest version and try again'), { status: 502 });
      cluster.write(rest);
      return { output: 'patched' };
    }
    return {};
  });
  const selected = { context: 'dev', namespace: object.metadata.namespace, resource, name: object.metadata.name, item: copy(cluster.object) };
  const view = { root: kindOverview(selected) };
  // What app.js does: the object read again and drawn again.
  selected.reload = async ({ draw = true } = {}) => { selected.item = copy(cluster.object); if (draw) view.root = kindOverview(selected); };
  const click = async (label, root = view.root) => { [...root.walk()].find(node => node.tagName === 'BUTTON' && textOf(node) === label).dispatch('click'); await settle(); };
  return { cluster, view, click, reopen: () => selected.reload() };
}

const user = name => ({ kind: 'User', name, apiGroup: 'rbac.authorization.k8s.io' });
function binding(...names) {
  const page = details('rolebindings', { kind: 'RoleBinding', metadata: { name: 'deployers', namespace: 'shop' }, roleRef: { kind: 'Role', name: 'deployer', apiGroup: 'rbac.authorization.k8s.io' }, subjects: names.map(user) });
  const field = name => [...$('#action-content').walk()].find(node => node.attributes.name === name);
  return { ...page,
    subjects: () => page.cluster.object.subjects.map(subject => subject.name),
    pick: name => { [...page.view.root.walk()].find(node => node.attributes['aria-label'] === `Select ${name}`).checked = true; },
    // Fills the open dialog and submits it; answers what it says.
    add: async (name, kind = 'User') => { field('kind').value = kind; field('name').value = name; const form = [...$('#action-content').walk()].find(node => node.tagName === 'FORM'); form.dispatch('submit'); await settle(); return textOf(form.children.at(-1)); },
  };
}

test('adding a subject after removing one does not grant the removed one again', async () => {
  const page = binding('alice', 'mallory');
  page.pick('mallory');
  await page.click('Remove selected');
  assert.deepEqual(page.subjects(), ['alice']);
  await page.click('Add subject');
  await page.add('bob');
  assert.deepEqual(page.subjects(), ['alice', 'bob']);
});

test('a second subject added from the same dialog keeps the first', async () => {
  const page = binding('alice');
  await page.click('Add subject');
  await page.add('bob');
  assert.equal(await page.add('carol'), 'Subject added.');
  assert.deepEqual(page.subjects(), ['alice', 'bob', 'carol']);
  assert.match(await page.add('carol'), /already/, 'the same one twice is said, not added twice');
  assert.deepEqual(page.subjects(), ['alice', 'bob', 'carol']);
});

test('a change somebody else made since the details were opened stays', async () => {
  const page = binding('alice', 'mallory');
  page.cluster.write({ subjects: ['alice', 'mallory', 'dave'].map(user) });
  page.pick('mallory');
  await page.click('Remove selected');
  assert.deepEqual(page.subjects(), ['alice', 'dave']);
});

test('a change that lands between the read and the write refuses the write instead of being undone', async () => {
  const page = binding('alice', 'mallory');
  page.cluster.between = () => { page.cluster.between = null; page.cluster.write({ subjects: ['alice', 'mallory', 'dave'].map(user) }); };
  await page.click('Add subject');
  assert.match(await page.add('bob'), /has been modified/);
  assert.deepEqual(page.subjects(), ['alice', 'mallory', 'dave']);
});

// The rows of a data editor: a key (written in the row, or typed into it) and its text.
function editor(resource, object) {
  const page = details(resource, object);
  const nodes = () => [...page.view.root.walk()].filter(node => node.className === 'data-row');
  const keyOf = row => { const node = [...row.walk()].find(part => /^data-key/.test(part.className)); return node.tagName === 'INPUT' ? node.value : textOf(node); };
  const row = key => nodes().find(node => keyOf(node) === key);
  const area = node => [...node.walk()].find(part => part.tagName === 'TEXTAREA');
  return { ...page,
    data: () => page.cluster.object.data,
    type: (key, value) => { area(row(key)).value = value; area(row(key)).dispatch('input'); },
    remove: key => page.click('Remove', row(key)),
    add: async (key, value) => { await page.click('Add key'); const fresh = nodes().at(-1); [...fresh.walk()].find(part => part.tagName === 'INPUT').value = key; area(fresh).value = value; area(fresh).dispatch('input'); },
    // The details closed, or another tab of them looked at, and opened again.
    reopen: async () => { page.view.root = el('div'); await settle(); await page.reopen(); },
    note: () => textOf([...page.view.root.walk()].find(node => node.className === 'draft-note')),
    rows: () => Object.fromEntries(nodes().map(node => [keyOf(node), area(node).value])),
  };
}
const configMap = data => editor('configmaps', { kind: 'ConfigMap', metadata: { name: 'settings', namespace: 'shop' }, data });
const said = () => [...$('#toast-region').children].map(node => node.dataset.message);

test('a ConfigMap value typed back to what it was before the last save is saved', async () => {
  const page = configMap({ LOG_LEVEL: 'info', MODE: 'fast' });
  page.type('LOG_LEVEL', 'debug'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'debug', MODE: 'fast' });
  page.type('LOG_LEVEL', 'info'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'info', MODE: 'fast' });
  assert.deepEqual(page.rows(), page.data(), 'the editor shows what the cluster has');
});

test('a ConfigMap key removed and added again keeps its new value, and one added can be removed', async () => {
  const page = configMap({ LOG_LEVEL: 'info' });
  await page.remove('LOG_LEVEL'); await page.add('LOG_LEVEL', 'debug'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'debug' });
  await page.add('TEMP_FLAG', 'on'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'debug', TEMP_FLAG: 'on' });
  await page.remove('TEMP_FLAG'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'debug' });
});

test('text typed for a new ConfigMap key without a name is not dropped by a save', async () => {
  const page = configMap({ LOG_LEVEL: 'info' });
  page.type('LOG_LEVEL', 'debug'); await page.add('', 'on'); await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'info' }, 'nothing is saved until the key has a name');
  assert.match(said().at(-1), /name/);
  assert.equal(page.rows()[''], 'on');
});

test('while a ConfigMap saves nothing can be typed or added that the saved data would then replace', async () => {
  const page = configMap({ LOG_LEVEL: 'info' });
  const nodes = () => [...page.view.root.walk()]; const add = () => nodes().find(node => node.tagName === 'BUTTON' && textOf(node) === 'Add key');
  const seen = []; page.cluster.saving = () => seen.push(Boolean(add().disabled));
  page.type('LOG_LEVEL', 'debug'); await page.click('Save changes');
  assert.deepEqual(seen, [true]);
  assert.ok(!add().disabled, 'afterwards it can');
});

test('a Secret value rolled back to what it was before the last save is saved', async () => {
  const page = editor('secrets', { kind: 'Secret', metadata: { name: 'login', namespace: 'shop' }, dataKeys: ['password'], data: { password: btoa('old') } });
  await page.click('Reveal values');
  page.type('password', 'new'); await page.click('Save changes');
  assert.equal(atob(page.data().password), 'new');
  assert.equal(page.rows().password, 'new', 'the values stay revealed');
  page.type('password', 'old'); await page.click('Save changes');
  assert.equal(atob(page.data().password), 'old');
});

test('revealing a Secret again reads it again, so an edit starts from what somebody else saved', async () => {
  const page = editor('secrets', { kind: 'Secret', metadata: { name: 'login', namespace: 'shop' }, dataKeys: ['password'], data: { password: btoa('old') } });
  await page.click('Reveal values'); await page.click('Hide values');
  page.cluster.write({ data: { password: btoa('rotated') } });
  await page.click('Reveal values');
  assert.equal(page.rows().password, 'rotated');
});

test('a value with Windows line ends that nobody touched is not written back with other ones', async () => {
  const script = '@echo off\r\necho hi\r\n';
  const page = configMap({ 'run.cmd': script, MODE: 'fast' });
  await page.click('Save changes');
  assert.match(said().at(-1), /No changes/);
  page.type('MODE', 'slow'); await page.click('Save changes');
  assert.deepEqual(page.data(), { 'run.cmd': script, MODE: 'slow' });
  const secret = editor('secrets', { kind: 'Secret', metadata: { name: 'login', namespace: 'shop' }, dataKeys: ['script', 'mode'], data: { script: btoa(script), mode: btoa('fast') } });
  await secret.click('Reveal values');
  secret.type('mode', 'slow'); await secret.click('Save changes');
  assert.equal(atob(secret.data().script), script);
});

test('what was typed into a ConfigMap is back when its details are opened again, until it is saved or discarded', async () => {
  const page = configMap({ LOG_LEVEL: 'info', MODE: 'fast', OLD: 'x' });
  page.type('LOG_LEVEL', 'debug'); await page.add('TEMP_FLAG', 'on'); await page.remove('OLD');
  await page.reopen();
  assert.deepEqual(page.rows(), { LOG_LEVEL: 'debug', MODE: 'fast', TEMP_FLAG: 'on' });
  assert.equal(page.note(), 'Your unsaved edit is back.Discard');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'info', MODE: 'fast', OLD: 'x' }, 'nothing is written by that');
  page.cluster.write({ data: { MODE: 'slow' } });
  await page.reopen();
  assert.deepEqual(page.rows(), { LOG_LEVEL: 'debug', MODE: 'slow', TEMP_FLAG: 'on' }, "somebody else's change is not undone");
  assert.match(page.note(), /has changed in the cluster/);
  await page.click('Save changes');
  assert.deepEqual(page.data(), { LOG_LEVEL: 'debug', MODE: 'slow', TEMP_FLAG: 'on' });
  assert.equal(page.note(), '', 'saved: no draft any more');
  page.type('MODE', 'slower'); await page.reopen(); await page.click('Discard');
  assert.deepEqual(page.rows(), page.data());
  await page.reopen();
  assert.equal(page.note(), '');
  page.type('MODE', 'slower'); page.type('MODE', 'slow'); await page.reopen();
  assert.equal(page.note(), '', 'typed back by hand');
});

test('a Secret value typed and not saved is back once the values are revealed again', async () => {
  const page = editor('secrets', { kind: 'Secret', metadata: { name: 'login', namespace: 'shop' }, dataKeys: ['user', 'password'], data: { user: btoa('app'), password: btoa('old') } });
  await page.click('Reveal values'); page.type('password', 'new');
  await page.click('Hide values'); await page.click('Reveal values');
  assert.deepEqual(page.rows(), { user: 'app', password: 'new' });
  await page.reopen(); await page.click('Reveal values');
  assert.deepEqual(page.rows(), { user: 'app', password: 'new' });
  await page.click('Discard');
  assert.deepEqual(page.rows(), { user: 'app', password: 'old' });
  await page.reopen(); await page.click('Reveal values');
  assert.equal(page.note(), '');
});
