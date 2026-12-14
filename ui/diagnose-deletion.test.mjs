// Stuck deleting: every fixture field and message is what the API server and the namespace
// controller really report.
import test from 'node:test';
import assert from 'node:assert/strict';
import { diagnoseDeletion } from './diagnose.js';

const NOW = Date.parse('2026-11-06T14:00:00Z');
const at = s => new Date(NOW + s * 1000).toISOString();
const pod = (dueIn, extra = {}) => ({ metadata: { name: 'web-1', namespace: 'shop', deletionTimestamp: at(dueIn), deletionGracePeriodSeconds: 120, finalizers: extra.finalizers }, spec: { nodeName: 'node-3', terminationGracePeriodSeconds: 120, containers: [{ name: 'app' }, { name: 'proxy' }] }, status: { phase: 'Running', containerStatuses: extra.statuses || [{ name: 'app', state: { running: {} } }, { name: 'proxy', state: { terminated: { exitCode: 0, reason: 'Completed' } } }] } });
const readyNode = { metadata: { name: 'node-3' }, status: { conditions: [{ type: 'Ready', status: 'True' }] } };

test('a pod still inside its grace period: the containers still stopping are named', () => {
  const [f] = diagnoseDeletion('pods', pod(45), { node: readyNode, now: NOW });
  assert.equal(f.code, 'deleting-grace'); assert.equal(f.tone, 'warn');
  assert.match(f.text, /grace period of 120 s/); assert.match(f.text, /45 s left/);
  assert.match(f.hints[0], /`app` is still running/);
  assert.match(f.hints[0], /preStop/);
});

test('a pod past its grace period held by finalizers names them', () => {
  const [f] = diagnoseDeletion('pods', pod(-900, { finalizers: ['batch.kubernetes.io/job-tracking', 'example.com/drain-hook'], statuses: [{ name: 'app', state: { terminated: { exitCode: 137 } } }] }), { node: readyNode, now: NOW });
  assert.equal(f.code, 'deleting-finalizers'); assert.equal(f.tone, 'bad');
  assert.match(f.text, /15 min/);
  assert.match(f.hints[0], /`batch.kubernetes.io\/job-tracking`, `example.com\/drain-hook`/);
  assert.match(f.hints[0], /controller that added/);
});

test('a pod on a node that is not ready goes only when the node reports back', () => {
  const node = { metadata: { name: 'node-3' }, status: { conditions: [{ type: 'Ready', status: 'Unknown', reason: 'NodeStatusUnknown', message: 'Kubelet stopped posting node status.' }] } };
  const [f] = diagnoseDeletion('pods', pod(-600), { node, now: NOW });
  assert.equal(f.code, 'deleting-node'); assert.match(f.text, /node-3 is not ready/); assert.match(f.text, /Kubelet stopped posting node status/);
  assert.match(f.hints[0], /until the node reports back/);
});

test('a namespace says which kinds and finalizers hold it, and that a broken APIService blocks it', () => {
  const ns = { metadata: { name: 'old-team', deletionTimestamp: at(-1200) }, spec: { finalizers: ['kubernetes'] }, status: { phase: 'Terminating', conditions: [
    { type: 'NamespaceDeletionDiscoveryFailure', status: 'True', reason: 'DiscoveryFailed', message: 'Discovery failed for some groups, 1 failing: unable to retrieve the complete list of server APIs: metrics.k8s.io/v1beta1: the server is currently unable to handle the request' },
    { type: 'NamespaceDeletionContentFailure', status: 'False', reason: 'ContentDeleted', message: 'All content successfully deleted, may be waiting on finalization' },
    { type: 'NamespaceContentRemaining', status: 'True', reason: 'SomeResourcesRemain', message: 'Some resources are remaining: persistentvolumeclaims. has 1 resource instances, pods. has 2 resource instances' },
    { type: 'NamespaceFinalizersRemaining', status: 'True', reason: 'SomeFinalizersRemain', message: 'Some content in the namespace has finalizers remaining: kubernetes.io/pvc-protection in 1 resource instances' },
  ] } };
  const findings = diagnoseDeletion('namespaces', ns, { now: NOW });
  assert.deepEqual(findings.map(f => f.code), ['ns-discovery', 'ns-content', 'ns-finalizers']);
  assert.match(findings[0].hints[0], /APIService.*metrics\.k8s\.io\/v1beta1.*every namespace/);
  assert.match(findings[1].text, /persistentvolumeclaims: 1, pods: 2/);
  assert.match(findings[2].text, /kubernetes\.io\/pvc-protection in 1/);
  assert.match(findings[0].text, /20 min/);
});

test('a claim held by pvc-protection names the pods that still mount it', () => {
  const pvc = { metadata: { name: 'data', namespace: 'shop', deletionTimestamp: at(-600), finalizers: ['kubernetes.io/pvc-protection'] }, status: { phase: 'Bound' } };
  const pods = [{ metadata: { name: 'db-0', namespace: 'shop' }, spec: { volumes: [{ name: 'd', persistentVolumeClaim: { claimName: 'data' } }] }, status: { phase: 'Running' } }, { metadata: { name: 'web', namespace: 'shop' }, spec: { volumes: [] } }];
  const [f] = diagnoseDeletion('persistentvolumeclaims', pvc, { pods, now: NOW });
  assert.equal(f.code, 'pvc-protection');
  assert.match(f.hints[0], /`db-0`/); assert.doesNotMatch(f.hints[0], /`web`/);
  const [free] = diagnoseDeletion('persistentvolumeclaims', pvc, { pods: [], now: NOW });
  assert.match(free.hints[0], /No pod mounts it now/);
});

test('nothing for objects that are not being deleted', () => {
  assert.deepEqual(diagnoseDeletion('pods', { metadata: { name: 'x' }, status: {} }, { now: NOW }), []);
});
