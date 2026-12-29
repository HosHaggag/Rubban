import test from 'node:test';
import assert from 'node:assert/strict';
import { healthTone, healthFacets, workloadState } from './health.js';

const deploy = (desired, ready, extra = {}) => ({ spec: { replicas: desired }, status: { readyReplicas: ready, updatedReplicas: desired, ...extra }, metadata: { generation: 2 } });

test('workload state in words', () => {
  assert.equal(workloadState('deployments', deploy(3, 3)).label, 'Healthy');
  assert.equal(workloadState('deployments', deploy(2, 0)).label, 'Unavailable');
  assert.equal(workloadState('deployments', deploy(3, 2)).label, 'Degraded');
  assert.equal(workloadState('deployments', deploy(0, 0)).label, 'Scaled to zero');
  assert.equal(workloadState('deployments', deploy(2, 0, { conditions: [{ type: 'Progressing', status: 'False', reason: 'ProgressDeadlineExceeded' }] })).label, 'Rollout stuck');
  assert.equal(workloadState('daemonsets', { status: { desiredNumberScheduled: 2, numberReady: 2, updatedNumberScheduled: 2 }, metadata: {} }).tone, 'good');
});

test('pod tones', () => {
  assert.equal(healthTone('pods', { status: { phase: 'Running', containerStatuses: [{ ready: true, state: { running: {} } }] } }), 'good');
  assert.equal(healthTone('pods', { status: { phase: 'Running', containerStatuses: [{ ready: false, state: { waiting: { reason: 'CrashLoopBackOff' } } }] } }), 'bad');
  assert.equal(healthTone('pods', { status: { phase: 'Pending' } }), 'warn');
  assert.equal(healthTone('pods', { status: { phase: 'Running', containerStatuses: [{ ready: false, state: { running: {} } }] } }), 'warn');
});

test('old replica sets at zero are not problems; facets only where health is known', () => {
  assert.equal(healthTone('replicasets', { spec: { replicas: 0 }, status: {} }), '');
  assert.equal(healthFacets('configmaps'), null);
  assert.deepEqual(healthFacets('pods').map(f => f.id), ['good', 'warn', 'bad']);
  assert.equal(healthTone('events', { type: 'Warning' }), 'warn');
});

test('facet chips classify each item once and remember it by the object', async () => {
  const { healthFacets } = await import('./health.js');
  const facets = healthFacets('pods');
  let reads = 0;
  const pod = { metadata: { name: 'p' }, get status() { reads++; return { phase: 'Running', conditions: [{ type: 'Ready', status: 'True' }], containerStatuses: [{ ready: true, state: { running: {} } }] }; } };
  const first = facets.classify(pod);
  const seen = reads;
  assert.equal(facets.classify(pod), first); assert.equal(facets.find(f => f.id === first).test(pod), true);
  assert.equal(reads, seen, 'the second look is a lookup');
  assert.equal(healthFacets('configmaps'), null);
});

test('a volume claim that is nearly full or stuck deleting is not a green row', async () => {
  const { healthTone } = await import('./health.js');
  const bound = { status: { phase: 'Bound' }, metadata: {} };
  assert.equal(healthTone('persistentvolumeclaims', bound), 'good');
  assert.equal(healthTone('persistentvolumeclaims', bound, { fill: 'warning' }), 'warn');
  assert.equal(healthTone('persistentvolumeclaims', bound, { fill: 'critical' }), 'bad');
  assert.equal(healthTone('persistentvolumeclaims', { status: { phase: 'Bound' }, metadata: { deletionTimestamp: '2026-12-14T10:00:00Z' } }), 'warn');
  assert.equal(healthTone('persistentvolumeclaims', { status: { phase: 'Pending' }, metadata: {} }), 'warn');
  assert.equal(healthTone('persistentvolumeclaims', { status: { phase: 'Lost' }, metadata: {} }), 'bad');
});

test('a TLS Secret whose certificate expired or is about to is toned like Problems', async () => {
  const { healthTone } = await import('./health.js');
  const day = 86_400_000;
  const secret = ms => ({ tlsCertificate: { notAfter: new Date(Date.now() + ms).toISOString() } });
  assert.equal(healthTone('secrets', secret(-2 * day)), 'bad');
  assert.equal(healthTone('secrets', secret(9 * day)), 'warn');
  assert.equal(healthTone('secrets', secret(90 * day)), '');
  assert.equal(healthTone('secrets', { type: 'Opaque' }), '');
});

test('Argo CD applications: the chips use Argo CD\'s words, a Degraded application under Degraded / missing', () => {
  const facets = healthFacets('applications.argoproj.io');
  assert.deepEqual(facets.map(f => f.label), ['Healthy', 'Progressing / out of sync', 'Degraded / missing']);
  assert.equal(facets.find(f => f.test({ status: { health: { status: 'Degraded' }, sync: { status: 'OutOfSync' } } })).label, 'Degraded / missing');
});

test('a kind of an operator has the tone of its status, a built-in kind without rules has none', () => {
  const failed = { status: { phase: 'Failed' } };
  assert.equal(healthTone('backups.velero.io', failed), 'bad');
  assert.equal(healthTone('certificates.cert-manager.io', { status: { conditions: [{ type: 'Ready', status: 'False', reason: 'DoesNotExist' }] } }), 'warn');
  assert.equal(healthTone('backups.velero.io', { status: { phase: 'WaitingForPluginOperations' } }), '');
  assert.equal(healthTone('persistentvolumes', failed), '');
  assert.equal(healthTone('applications.argoproj.io', { status: { health: { status: 'Healthy' }, sync: { status: 'OutOfSync' } } }), 'warn', 'its own rules come first');
  assert.equal(healthFacets('backups.velero.io'), null, 'and no filter chips');
});
