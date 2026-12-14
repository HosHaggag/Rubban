import test from 'node:test';
import assert from 'node:assert/strict';
import { groupProblems, workloadOfPod, totalsOf } from './problems-group.js';

const p = (name, title, severity = 'critical', extra = {}) => ({ id: `${name}|${title}`, context: 'prod', resource: 'pods', namespace: 'shop', name, severity, title, ...extra });

test('pod names map to their workload', () => {
  assert.equal(workloadOfPod('checkout-worker-6dcd857f99-4gsfj'), 'checkout-worker');
  assert.equal(workloadOfPod('session-store-2'), 'session-store');
  assert.equal(workloadOfPod('edge-gateway-v99v8'), 'edge-gateway');
  assert.equal(workloadOfPod('plain'), 'plain');
});

test('pods of one workload failing the same way become one row', () => {
  const groups = groupProblems([p('checkout-worker-6dcd857f99-4gsfj', 'CrashLoopBackOff'), p('checkout-worker-6dcd857f99-rjcsq', 'CrashLoopBackOff')]);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].owner, 'checkout-worker');
  assert.equal(groups[0].members.length, 2);
});

test('a restart warning is folded into the same pod\'s crash-loop row', () => {
  const groups = groupProblems([p('cw-6dcd857f99-4gsfj', 'CrashLoopBackOff'), p('cw-6dcd857f99-4gsfj', '5 restarts', 'warning'), p('api-6dcd857f99-aaaaa', '3 restarts', 'warning')]);
  assert.deepEqual(groups.map(g => g.title), ['CrashLoopBackOff', '3 restarts']);
});

test('critical first, and totals count every problem', () => {
  const list = [p('a-1', 'Job failed', 'warning', { resource: 'jobs', name: 'a' }), p('b-6dcd857f99-aaaaa', 'ImagePullBackOff')];
  assert.equal(groupProblems(list)[0].severity, 'critical');
  const totals = totalsOf(list);
  assert.equal(totals.critical, 1); assert.equal(totals.warning, 1); assert.equal(totals.clusters.size, 1);
});

test('ErrImagePull and ImagePullBackOff of one workload are one row', () => {
  const groups = groupProblems([p('fc-6fb954d645-dscq5', 'ErrImagePull'), p('fc-6fb954d645-xvbf7', 'ImagePullBackOff')]);
  assert.equal(groups.length, 1); assert.equal(groups[0].members.length, 2);
});

test('pods group by their real owner; a pod without one is its own row', () => {
  const p = (name, workload, title = 'Unschedulable') => ({ id: `prod|pods|incidents|${name}|x`, context: 'prod', resource: 'pods', namespace: 'incidents', name, severity: 'critical', title, workload });
  const groups = groupProblems([p('unschedulable', null), p('unschedulable-claim', null), p('unschedulable-ports', null), p('web-5d8f7c9b8-abcde', { kind: 'Deployment', name: 'web' }), p('web-5d8f7c9b8-fghij', { kind: 'Deployment', name: 'web' }), p('web-0', { kind: 'StatefulSet', name: 'web' })]);
  const rows = groups.map(g => `${g.owner}:${g.members.length}`).sort();
  assert.deepEqual(rows, ['unschedulable-claim:1', 'unschedulable-ports:1', 'unschedulable:1', 'web:1', 'web:2']);
  // Records without owner information (older callers) still fall back to the name.
  assert.equal(groupProblems([p('edge-gateway-v99v8', undefined, 'CrashLoopBackOff'), p('edge-gateway-x7k2p', undefined, 'CrashLoopBackOff')]).length, 1);
});
