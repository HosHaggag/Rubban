// The editors in the details: what they write is worked out from what the cluster has at that moment,
// not from what it had when the details were opened.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state, $ } = await import('./kit.js');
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
function details(resource, object) {
  state.context = 'dev';
  const cluster = { object: merge(object, { metadata: { resourceVersion: '1' } }), between: null };
  cluster.write = patch => { merge(cluster.object, patch); cluster.object.metadata.resourceVersion = String(Number(cluster.object.metadata.resourceVersion) + 1); };
  browser.respondWith(({ path, body }) => {
    if (path === '/api/resource') { const answer = copy(cluster.object); cluster.between?.(); return answer; }
    if (path === '/api/patch') {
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
  selected.reload = async () => { selected.item = copy(cluster.object); view.root = kindOverview(selected); };
  const click = async (label, root = view.root) => { [...root.walk()].find(node => node.tagName === 'BUTTON' && textOf(node) === label).dispatch('click'); await settle(); };
  return { cluster, view, click };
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
