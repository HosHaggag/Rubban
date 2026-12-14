import test from 'node:test';
import assert from 'node:assert/strict';
import { groupProblems, workloadOfPod, totalsOf, workloadProblemId, causeId } from './problems-group.js';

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

test('critical first, and totals count the rows they are given', () => {
  const list = [p('a-1', 'Job failed', 'warning', { resource: 'jobs', name: 'a' }), p('b-6dcd857f99-aaaaa', 'ImagePullBackOff')];
  assert.equal(groupProblems(list)[0].severity, 'critical');
  const totals = totalsOf(groupProblems(list));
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

// A Deployment that is only "N/M available" and the pods that explain it.
const deploy = (name, count = '1/2 available', extra = {}) => ({ id: `prod|deployments|shop|${name}|unavailable`, context: 'prod', resource: 'deployments', namespace: 'shop', name, severity: 'critical', title: 'Fewer replicas than requested', detail: count, since: '2026-12-14T10:00:00Z', ...extra });
const pod = (name, workload, title, extra = {}) => ({ id: `prod|pods|shop|${name}|waiting-CrashLoopBackOff`, context: 'prod', resource: 'pods', namespace: 'shop', name, severity: 'critical', title, detail: 'CrashLoopBackOff · it ran out of memory', workload, ...extra });

test('a workload row takes its failing pods in: titled by the cause, the count kept second', () => {
  const groups = groupProblems([deploy('api'), pod('api-7c66c444db-00000', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting')]);
  assert.equal(groups.length, 1, 'one row for the incident');
  const [row] = groups;
  assert.equal(row.resource, 'deployments', 'opening it opens the workload');
  assert.equal(row.name, 'api');
  assert.equal(row.title, 'Out of memory, restarting');
  assert.match(row.detail, /^1\/2 available · CrashLoopBackOff/);
  assert.equal(row.id, 'prod|deployments|shop|api|unavailable|cause:Out of memory, restarting', 'an id per cause');
  assert.deepEqual(row.pods.map(m => m.name), ['api-7c66c444db-00000'], 'Logs reaches the failing pod');
  assert.deepEqual(row.members.map(m => m.id), [row.id], 'Snooze snoozes this cause of the workload');
  assert.equal(totalsOf(groups).critical, 1, 'the counts are of incidents');
});

test('the row keeps its id when the pods are replaced', () => {
  const before = groupProblems([deploy('api'), pod('api-7c66c444db-00000', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting')]);
  const after = groupProblems([deploy('api'), pod('api-7c66c444db-99999', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting')]);
  assert.equal(after[0].id, before[0].id);
  assert.equal(causeId(workloadProblemId(pod('api-x', { kind: 'Deployment', name: 'api' }, 'x')), 'Out of memory, restarting'), before[0].id, 'a pod names the row that shows it');
  assert.equal(workloadProblemId(pod('job-x', { kind: 'Job', name: 'nightly' }, 'x')), '');
});

test('one row per cause; pods of other workloads and bare pods stay apart', () => {
  const groups = groupProblems([deploy('api', '0/3 available'),
    pod('api-7c66c444db-00000', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting'), pod('api-7c66c444db-00001', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting'),
    pod('api-7c66c444db-00002', { kind: 'Deployment', name: 'api' }, 'ImagePullBackOff'),
    pod('web-6dcd857f99-aaaaa', { kind: 'Deployment', name: 'web' }, 'ImagePullBackOff'), pod('lonely', null, 'Unschedulable')]);
  const rows = groups.map(g => `${g.resource}:${g.name}:${g.title}:${(g.pods || g.members).length}`).sort();
  assert.deepEqual(rows, ['deployments:api:ImagePullBackOff:1', 'deployments:api:Out of memory, restarting:2', 'pods:lonely:Unschedulable:1', 'pods:web-6dcd857f99-aaaaa:ImagePullBackOff:1']);
});

test('a workload whose cause is its own is left as it is, and so are its pods', () => {
  const groups = groupProblems([deploy('api', '1/2 available · exceeded quota', { title: 'Pods cannot be created' }), pod('api-7c66c444db-00000', { kind: 'Deployment', name: 'api' }, 'Out of memory, restarting')]);
  assert.deepEqual(groups.map(g => g.resource).sort(), ['deployments', 'pods']);
  assert.equal(groups.find(g => g.resource === 'deployments').title, 'Pods cannot be created');
});

test('a StatefulSet in another namespace or cluster does not take pods that are not its own', () => {
  const sts = deploy('db', '1/3 available', { id: 'prod|statefulsets|shop|db|unavailable', resource: 'statefulsets' });
  const elsewhere = pod('db-0', { kind: 'StatefulSet', name: 'db' }, 'Out of memory, restarting', { namespace: 'other' });
  const mine = pod('db-1', { kind: 'StatefulSet', name: 'db' }, 'Out of memory, restarting');
  const groups = groupProblems([sts, elsewhere, mine]);
  assert.deepEqual(groups.map(g => `${g.resource}:${g.namespace}`).sort(), ['pods:other', 'statefulsets:shop']);
  assert.equal(groups.find(g => g.resource === 'statefulsets').pods[0].name, 'db-1');
});

test('the words of a folded row do not count pods: one sentence reads right for one or many (U-003)', async () => {
  const { evaluate } = await import('./problems-rules.js');
  const { diagnosePod } = await import('./diagnose.js');
  const now = Date.parse('2026-12-15T00:00:00Z');
  const pod = { metadata: { name: 'stranded-7c66c444db-00000', namespace: 'incidents', creationTimestamp: '2026-12-14T00:00:00Z' }, spec: { nodeName: 'node-down' }, status: { phase: 'Running', conditions: [{ type: 'Ready', status: 'False', reason: 'NodeNotReady', lastTransitionTime: '2026-12-14T23:00:00Z' }] } };
  const [row] = evaluate('pods', [pod], { context: 'c', now });
  const [card] = diagnosePod(pod, { now, nodes: [] });
  for (const text of [row.detail, ...card.hints]) assert.doesNotMatch(text, /\bthis pod\b|\bthe pod is\b|\ba replacement\b/i, text);
});
