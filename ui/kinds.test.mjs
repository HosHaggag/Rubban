// The columns of the lists (kinds.js) as far as they need no browser: what a row's stamp is made of,
// and that its status is the one of the details.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

installFakeBrowser();
const { pageContext, detailStatus, kindColumns } = await import('./kinds.js');
const { createUsage } = await import('./usage.js');

const pod = (name, version, { app = name.split('-')[0], node = 'n1', cpu = '100m', phase = 'Running', claim } = {}) => ({ kind: 'Pod', metadata: { uid: name, name, namespace: 'shop', resourceVersion: version, labels: { app } }, spec: { nodeName: node, containers: [{ name: 'c', resources: { requests: { cpu } } }], volumes: claim ? [{ persistentVolumeClaim: { claimName: claim } }] : [] }, status: { phase } });
const row = (kind, name, spec = {}) => ({ kind, metadata: { uid: name, name, namespace: 'shop', resourceVersion: '1' }, spec });
const web = row('Deployment', 'web', { selector: { matchLabels: { app: 'web' } } });

test('a row is made anew for a change it shows, not for one of any pod in the cluster', () => {
  const ctx = pageContext(createUsage({ api: async () => ({}) }));
  const rows = { web, node: row('Node', 'n1'), namespace: row('Namespace', 'shop'), service: row('Service', 'web', { selector: { app: 'web' } }), budget: row('PodDisruptionBudget', 'web', { selector: { matchLabels: { app: 'web' } } }), claim: row('PersistentVolumeClaim', 'data') };
  const shown = pods => { ctx.setPods(pods); return Object.fromEntries(Object.entries(rows).map(([id, item]) => [id, ctx.shows(item)])); };
  const changed = (from, to) => Object.keys(rows).filter(id => from[id] !== to[id]);
  const start = shown([pod('web-1', '1', { claim: 'data' }), pod('api-1', '1')]);
  assert.deepEqual(changed(start, shown([pod('web-1', '2', { claim: 'data' }), pod('api-1', '7')])), [], 'pods that changed in nothing a row shows');
  assert.deepEqual(changed(start, shown([pod('web-1', '1', { claim: 'data' }), pod('api-1', '2', { cpu: '1' })])), ['node', 'namespace'], 'the requests of a pod of another workload');
  assert.deepEqual(changed(start, shown([pod('web-1', '2', { claim: 'data', phase: 'Failed' }), pod('api-1', '1')])), ['web', 'node', 'namespace'], 'its own pod ended');
  assert.deepEqual(changed(start, shown([pod('web-2', '1', { claim: 'data' }), pod('api-1', '1')])), ['claim'], 'the pod named in the row');
  assert.deepEqual(changed(start, shown(null)), ['web', 'node', 'namespace', 'claim'], 'the pods can no longer be read');
});

test('the details say what the row in the list says', () => {
  const available = { type: 'Available', status: 'True' };
  const cases = [
    ['deployments', { kind: 'Deployment', spec: { replicas: 2 }, status: { readyReplicas: 2, updatedReplicas: 1, conditions: [available, { type: 'Progressing', status: 'False', reason: 'ProgressDeadlineExceeded' }] } }, ['Rollout stuck', 'bad']],
    ['deployments', { kind: 'Deployment', spec: { replicas: 2 }, status: { readyReplicas: 2, updatedReplicas: 1, conditions: [available] } }, ['Rolling out', 'warn']],
    ['deployments', { kind: 'Deployment', spec: { replicas: 0 }, status: { conditions: [available] } }, ['Scaled to zero', '']],
    ['deployments', { kind: 'Deployment', spec: { replicas: 1 }, status: { conditions: [{ type: 'Available', status: 'False', reason: 'MinimumReplicasUnavailable' }, { type: 'ReplicaFailure', status: 'True', reason: 'FailedCreate' }] } }, ['Failing', 'bad']],
    ['statefulsets', { kind: 'StatefulSet', spec: { replicas: 3 }, status: { readyReplicas: 3, updatedReplicas: 3 } }, ['Healthy', 'good']],
    ['daemonsets', { kind: 'DaemonSet', status: { desiredNumberScheduled: 3, numberReady: 1, updatedNumberScheduled: 3 } }, ['Degraded', 'warn']],
    ['jobs', { kind: 'Job', status: { succeeded: 1, conditions: [{ type: 'Complete', status: 'True' }] } }, ['Complete', 'good']],
    ['jobs', { kind: 'Job', status: { failed: 4, conditions: [{ type: 'Failed', status: 'True' }] } }, ['Failed', 'bad']],
    ['jobs', { kind: 'Job', status: { active: 1 } }, ['Running', 'info']],
    ['pods', { kind: 'Pod', status: { phase: 'Running', containerStatuses: [{ ready: false }] } }, ['Running · not ready', 'warn']],
  ];
  const textOf = node => node.textContent || node.children.map(textOf).join('');
  for (const [resource, item, expected] of cases) {
    assert.deepEqual(detailStatus(item), expected);
    assert.equal(textOf(kindColumns(resource, pageContext(null)).find(column => column.title === 'Status').render(item)), expected[0]);
  }
  assert.deepEqual(detailStatus({ ...cases[6][1], metadata: { deletionTimestamp: '2026-12-29T00:00:00Z' } }), ['Terminating', 'warn']);
});
