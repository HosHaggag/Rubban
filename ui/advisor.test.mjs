// Advisor › Fix…: what is reviewed and applied is the change the finding names, not the whole object.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { analyze } = await import('./advisor-rules.js');
const { openFix } = await import('./advisor.js');

const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const textOf = node => [node.textContent, ...[...node.walk()].map(part => part.textContent)].join(' ').trim();
// The dialog's button with this label (Review, Apply 1 change).
const button = label => document.querySelector('#action-dialog').querySelectorAll('button').find(node => textOf(node).startsWith(label));
const review = async () => { button('Review').dispatch('click'); await tick(); await tick(); };

// Applied by a pipeline without a replica count, which an autoscaler then set to 6.
const template = { metadata: { labels: { app: 'api' } }, spec: { containers: [{ name: 'app', image: 'api:1.2.3', ports: [{ containerPort: 8080 }] }] } };
const live = { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'api', namespace: 'shop', annotations: { 'kubectl.kubernetes.io/last-applied-configuration': JSON.stringify({ spec: { template } }) } }, spec: { replicas: 6, selector: { matchLabels: { app: 'api' } }, template } };
const findingOf = (rule, objects) => analyze(objects).findings.find(finding => finding.rule === rule);

test('Fix… sends the patch alone: no other field of the object is recorded as applied', { timeout: 2000 }, async () => {
  const finding = findingOf('readiness-missing', { deployments: [live] });
  browser.respondWith(request => ({
    '/api/resource': live,
    '/api/patch/preview': { before: 'replicas: 6\n', after: 'readinessProbe: {}\nreplicas: 6\n', changed: true, objects: [{ kind: 'Deployment', namespace: 'shop', name: 'api', changed: true }], warnings: [], error: '', previewHash: 'h1' },
  })[request.path] || { output: 'deployment.apps/api patched' });
  const sent = () => browser.writes().map(({ path, body }) => ({ path, body }));
  const body = { context: 'prod', namespace: 'shop', resource: 'deployments', name: 'api', type: 'strategic',
    patch: { spec: { template: { spec: { containers: [{ name: 'app', readinessProbe: { tcpSocket: { port: 8080 }, periodSeconds: 10 } }] } } } } };
  await openFix(finding, 'prod'); await review();
  assert.deepEqual(sent(), [{ path: '/api/patch/preview', body }]);
  button('Apply 1 change').dispatch('click'); await tick(); await tick();
  assert.deepEqual(sent().slice(1), [{ path: '/api/patch', body: { ...body, previewHash: 'h1' } }]);
});

test('a finding whose fix is a new object still goes out as a manifest', { timeout: 2000 }, async () => {
  browser.requests.length = 0;
  const finding = findingOf('pdb-missing', { deployments: [live], poddisruptionbudgets: [] });
  browser.respondWith(() => ({ diff: '', changed: false, objects: [], warnings: [], error: '' }));
  await openFix(finding, 'prod'); await review();
  assert.deepEqual(browser.requests.map(request => request.path), ['/api/apply/preview'], 'and the object it is about is not read');
  assert.match(browser.requests[0].body.yaml, /^apiVersion: policy\/v1\nkind: PodDisruptionBudget\n/);
});
