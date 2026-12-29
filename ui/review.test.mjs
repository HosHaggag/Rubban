// Review → Apply of a patch: what is reviewed is the patch, what is shown is the object before and after
// it, and what is applied is exactly the reviewed patch (Rightsizing's Apply…).
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { el, hooks } = await import('./kit.js');
const { reviewBar } = await import('./review.js');

const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const textOf = node => [node.textContent, ...[...node.walk()].map(part => part.textContent)].join('');
const buttons = bar => [...bar.walk()].filter(node => node.tagName === 'BUTTON');
const patch = { spec: { template: { spec: { containers: [{ name: 'app', resources: { requests: { cpu: '150m' } } }] } } } };
const object = cpu => `kind: Deployment\nspec:\n  replicas: 5\n  template:\n    spec:\n      containers:\n        - image: api:9.9.9\n          name: app\n          resources:\n            requests:\n              cpu: ${cpu}\n`;

test('a patch is reviewed and applied as a patch of its object, and the review shows only what it changes', { timeout: 2000 }, async () => {
  browser.respondWith(request => (request.path === '/api/patch/preview'
    ? { before: object('100m'), after: object('150m'), changed: true, objects: [{ kind: 'Deployment', namespace: 'shop', name: 'api', created: false, changed: true }], warnings: [], error: '', previewHash: 'h1' }
    : { output: 'deployment.apps/api patched' }));
  const editor = el('textarea', { value: JSON.stringify(patch, null, 2) });
  const bar = reviewBar({ editor, target: { context: 'prod', namespace: 'shop' }, patch: { resource: 'deployments', name: 'api' }, confirmText: 'x', confirmName: 'api' });
  const [review, apply] = buttons(bar);
  assert.equal(apply.disabled, true, 'nothing can be applied before the review');
  review.dispatch('click'); await tick(); await tick();
  const changed = [...bar.walk()].filter(node => /diff-(add|del)$/.test(node.className)).map(node => node.textContent.trim());
  assert.deepEqual(changed, ['-              cpu: 100m', '+              cpu: 150m'], 'the image and the replicas are not part of the change');
  assert.equal(apply.textContent, 'Apply 1 change');
  apply.dispatch('click'); await tick(); await tick();
  const body = { context: 'prod', namespace: 'shop', resource: 'deployments', name: 'api', type: 'strategic', patch };
  assert.deepEqual(browser.writes(), [{ method: 'POST', path: '/api/patch/preview', query: {}, body }, { method: 'POST', path: '/api/patch', query: {}, body: { ...body, previewHash: 'h1' } }]);
});

test('a workload is read before the apply that changes it, so that Undo on its rollout card knows what it goes back to', { timeout: 2000 }, async t => {
  const steps = [];
  t.after(() => { delete hooks.beforeRollout; delete hooks.trackRollout; });
  hooks.beforeRollout = async ref => { steps.push(`read ${ref.kind} ${ref.namespace}/${ref.name} on ${ref.context}`); return { template: `${ref.name} as it was` }; };
  hooks.trackRollout = (ref, options) => steps.push([ref.name, options]);
  const objects = [{ kind: 'Deployment', namespace: 'shop', name: 'api', created: false, changed: true }, { kind: 'Deployment', namespace: 'shop', name: 'web', created: true, changed: true }, { kind: 'Deployment', namespace: 'shop', name: 'same', created: false, changed: false }];
  browser.respondWith(request => { if (request.path === '/api/apply') steps.push('apply'); return request.path === '/api/apply/preview' ? { diff: 'diff -u a b\n@@ -1 +1 @@\n-a\n+b\n', changed: true, objects, warnings: [], error: '', previewHash: 'h3' } : { output: 'configured' }; });
  const bar = reviewBar({ editor: el('textarea', { value: 'kind: List' }), target: { context: 'prod', namespace: 'shop' } });
  const [review, apply] = buttons(bar);
  review.dispatch('click'); await tick(); await tick();
  apply.dispatch('click'); await tick(); await tick();
  assert.deepEqual(steps, ['read Deployment shop/api on prod', 'apply', ['api', { action: 'apply', before: { template: 'api as it was' } }], ['web', { action: 'create', before: null }]]);
});

test('a patch that changes nothing leaves Apply off and says so', { timeout: 2000 }, async () => {
  browser.respondWith(() => ({ before: object('150m'), after: object('150m'), changed: false, objects: [], warnings: [], error: '', previewHash: 'h2' }));
  const bar = reviewBar({ editor: el('textarea', { value: JSON.stringify(patch) }), target: { context: 'prod', namespace: 'shop' }, patch: { resource: 'deployments', name: 'api' } });
  const [review, apply] = buttons(bar);
  review.dispatch('click'); await tick(); await tick();
  assert.equal(apply.disabled, true);
  assert.match(textOf(bar), /the object already has these values/);
});
