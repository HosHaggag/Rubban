import test from 'node:test';
import assert from 'node:assert/strict';
import { createProblemStore } from './problems.js';
import { groupProblems } from './problems-group.js';

const MIN = 60_000;
function harness({ argo = false } = {}) {
  let clock = Date.parse('2026-05-01T12:00:00Z');
  const timers = []; const storage = {}; const feeds = []; let changes = 0;
  const liveList = options => feeds.push(options);
  const store = createProblemStore({
    liveList, hasArgo: () => argo, now: () => clock,
    readStore: (key, fallback) => storage[key] ?? fallback, writeStore: (key, value) => { storage[key] = value; },
    setTimer: (fn, ms) => { timers.push({ fn, ms, live: true }); return timers.length; },
    clearTimer: id => { if (timers[id - 1]) timers[id - 1].live = false; },
    onChange: () => { changes++; },
  });
  const flush = () => { for (const timer of [...timers]) if (timer.live && timer.ms === 1000) { timer.live = false; timer.fn(); } };
  return { store, feeds, timers, storage, flush, advance: ms => { clock += ms; }, changes: () => changes, feedFor: (context, resource) => feeds.filter(f => f.context === context && f.resource === resource).at(-1) };
}
const crashing = (name, ns = 'shop') => ({ metadata: { name, namespace: ns, creationTimestamp: '2026-05-01T10:00:00Z' }, status: { phase: 'Running', containerStatuses: [{ name: 'app', state: { waiting: { reason: 'CrashLoopBackOff' } } }] } });

test('feeds open only after the first render of a tab on that cluster, for every watched kind, all namespaces', () => {
  const h = harness();
  h.store.sync(['prod']);
  assert.equal(h.feeds.length, 0);
  h.store.contextRendered('prod');
  assert.deepEqual(h.feeds.map(f => f.resource).sort(), ['cronjobs', 'daemonsets', 'deployments', 'events', 'horizontalpodautoscalers', 'jobs', 'namespaces', 'nodes', 'persistentvolumeclaims', 'pods', 'resourcequotas', 'secrets', 'statefulsets', 'storageclasses']);
  assert.ok(h.feeds.every(f => f.context === 'prod' && f.namespace === '*' && f.signal instanceof AbortSignal));
  h.store.contextRendered('prod');
  assert.equal(h.feeds.length, 14, 'rendering again does not subscribe again');
});

test('Argo CD applications are watched only when the cluster has them', () => {
  const withArgo = harness({ argo: true }); withArgo.store.sync(['prod']); withArgo.store.contextRendered('prod');
  assert.ok(withArgo.feeds.some(f => f.resource === 'applications.argoproj.io'));
  const without = harness(); without.store.sync(['prod']); without.store.contextRendered('prod');
  assert.ok(!without.feeds.some(f => f.resource === 'applications.argoproj.io'));
});

test('data from a feed becomes problems, debounced, and counted per cluster', () => {
  const h = harness();
  h.store.sync(['prod', 'staging']); h.store.contextRendered('prod'); h.store.contextRendered('staging');
  h.feedFor('staging', 'pods').onData([crashing('api')]);
  assert.deepEqual(h.store.all(), [], 'nothing before the debounce fires');
  h.flush();
  const [problem] = h.store.all();
  assert.equal(problem.context, 'staging'); assert.equal(problem.title, 'Crash loop: the container keeps exiting');
  assert.deepEqual(h.store.countsFor('staging'), { critical: 1, warning: 0, info: 0 });
  assert.deepEqual(h.store.countsFor('prod'), { critical: 0, warning: 0, info: 0 });
  assert.deepEqual(h.store.totals(), { critical: 1, warning: 0, info: 0 });
});

test('closing the last tab of a cluster removes its problems and aborts its feeds', () => {
  const h = harness();
  h.store.sync(['prod', 'staging']); h.store.contextRendered('staging');
  const signal = h.feedFor('staging', 'pods').signal;
  h.feedFor('staging', 'pods').onData([crashing('api')]); h.flush();
  assert.equal(h.store.all().length, 1);
  h.store.sync(['prod']);
  assert.equal(signal.aborted, true);
  assert.deepEqual(h.store.all(), []);
  assert.deepEqual(h.store.contexts(), []);
});

test('snoozing hides a problem for an hour, then it comes back', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  h.feedFor('prod', 'pods').onData([crashing('api'), crashing('web')]); h.flush();
  const [first] = h.store.all();
  h.store.snooze(first.id);
  assert.equal(h.store.all().length, 1);
  assert.equal(h.store.isSnoozed(first.id), true);
  assert.ok(h.storage['rubban.problems.snoozed'][first.id] > 0);
  h.advance(59 * MIN); assert.equal(h.store.all().length, 1);
  h.advance(2 * MIN); assert.equal(h.store.all().length, 2);
});

test('a snoozed problem is not gone: it can be listed with the time it comes back, and woken', () => {
  const h = harness();
  h.store.sync(['prod', 'staging']); h.store.contextRendered('prod'); h.store.contextRendered('staging');
  h.feedFor('prod', 'pods').onData([crashing('api')]); h.feedFor('staging', 'pods').onData([crashing('web')]); h.flush();
  assert.deepEqual(h.store.snoozed(), []);
  for (const problem of h.store.all()) h.store.snooze(problem.id);
  assert.deepEqual(h.store.all(), []);
  assert.deepEqual(h.store.snoozed().map(row => [row.context, row.name, row.snoozedUntil]), [['prod', 'api', Date.parse('2026-05-01T13:00:00Z')], ['staging', 'web', Date.parse('2026-05-01T13:00:00Z')]]);
  h.store.wake(h.store.snoozed('prod')[0]);
  assert.deepEqual(h.store.all().map(problem => problem.name), ['api']);
  assert.deepEqual(h.store.snoozed('prod'), []);
  assert.equal(h.store.snoozed('staging').length, 1);
  // When the hour is over the badge and the pages are drawn again, though nothing in the cluster changed.
  h.advance(61 * MIN); const before = h.changes();
  h.feedFor('prod', 'pods').onData([crashing('api')]); h.flush();
  assert.equal(h.changes(), before + 1);
  assert.deepEqual(h.store.snoozed(), []);
});

test('a cluster whose every feed failed is one information problem, flagged when credentials are the cause, and the feeds are retried', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  for (const feed of h.feeds) feed.onError(Object.assign(new Error('credentials expired'), { code: 'credentials' }));
  h.flush();
  const [problem] = h.store.all();
  assert.equal(problem.severity, 'info'); assert.equal(problem.title, 'Cluster not reachable'); assert.equal(problem.credentials, true); assert.equal(problem.resource, 'cluster');
  const before = h.feeds.length;
  h.timers.filter(t => t.ms === 30_000 && t.live).slice(1).forEach(t => t.fn()); // the first 30 s timer is the clock tick
  assert.equal(h.feeds.length, before + 14, 'every failed kind is subscribed again');
  h.feedFor('prod', 'pods').onData([]); h.flush();
  assert.deepEqual(h.store.all(), [], 'the row goes as soon as one feed works again');
});

test('one refused feed is not an unreachable cluster, and a refusal is not retried', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const before = h.timers.length;
  h.feedFor('prod', 'nodes').onError(Object.assign(new Error('nodes is forbidden'), { status: 403 }));
  h.flush();
  assert.deepEqual(h.store.all(), []);
  assert.equal(h.timers.filter(t => t.ms === 30_000).length, h.timers.slice(0, before).filter(t => t.ms === 30_000).length, 'no retry for a 403');
  h.feedFor('prod', 'pods').onError(new Error('timeout'));
  h.flush();
  assert.deepEqual(h.store.all(), [], 'two of seven feeds failing is still a reachable cluster');
});

test('the UI is only told when what it shows changed, and Argo is subscribed once', () => {
  const h = harness({ argo: true });
  h.store.sync(['prod']); h.store.contextRendered('prod');
  assert.equal(h.feeds.filter(f => f.resource === 'applications.argoproj.io').length, 1);
  h.store.sync(['prod']); h.store.sync(['prod']);
  assert.equal(h.feeds.filter(f => f.resource === 'applications.argoproj.io').length, 1, 'syncing again does not subscribe again');
  h.feedFor('prod', 'pods').onData([crashing('api')]); h.flush();
  const after = h.changes();
  h.feedFor('prod', 'pods').onData([crashing('api')]); h.flush();
  h.timers.filter(t => t.ms === 30_000 && t.live).forEach(t => t.fn());
  assert.equal(h.changes(), after, 'the same problems are not announced again');
  h.feedFor('prod', 'pods').onData([crashing('api'), crashing('web')]); h.flush();
  assert.equal(h.changes(), after + 1);
});

test('problems that need five minutes of evidence use the time they were first seen', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const sts = { metadata: { name: 'db', namespace: 'shop' }, spec: { replicas: 3 }, status: { readyReplicas: 2 } };
  h.feedFor('prod', 'statefulsets').onData([sts]); h.flush();
  assert.deepEqual(h.store.all(), []);
  h.advance(6 * MIN);
  h.store.sync(['prod']);
  h.timers.filter(t => t.ms === 30_000 && t.live).forEach(t => t.fn());
  assert.equal(h.store.all()[0]?.detail, '2/3 available');
  h.feedFor('prod', 'statefulsets').onData([{ ...sts, status: { readyReplicas: 3 } }]); h.flush();
  assert.deepEqual(h.store.all(), []);
  h.advance(10 * MIN);
  h.feedFor('prod', 'statefulsets').onData([sts]); h.flush();
  assert.deepEqual(h.store.all(), [], 'a problem that comes back starts its five minutes again');
});

test('a DaemonSet rolling over its nodes one by one is no problem until one of them does not come up', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const show = updated => { h.feedFor('prod', 'daemonsets').onData([{ metadata: { name: 'agent', namespace: 'kube-system' }, spec: { updateStrategy: { rollingUpdate: { maxUnavailable: 1 } } }, status: { desiredNumberScheduled: 100, updatedNumberScheduled: updated, numberAvailable: 99 } }]); h.flush(); };
  const minute = () => { h.advance(MIN); h.timers.filter(t => t.ms === 30_000).at(-1).fn(); }; // the newest clock tick
  for (let node = 1; node <= 40; node++) { show(node); minute(); assert.deepEqual(h.store.all(), [], `after ${node} minutes`); }
  for (let i = 0; i < 5; i++) minute();
  assert.deepEqual(h.store.all().map(p => `${p.severity}: ${p.title} · ${p.detail}`), ['critical: Fewer replicas than requested · 99/100 available']);
  show(41);
  assert.deepEqual(h.store.all(), [], 'it moves again');
});

test('destroy stops everything', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const signal = h.feedFor('prod', 'pods').signal;
  h.store.destroy();
  assert.equal(signal.aborted, true);
  assert.deepEqual(h.store.contexts(), []);
});

test('volume usage is read once a minute per open cluster and feeds the claim rule', async () => {
  const asked = [];
  let clock = Date.parse('2026-05-01T12:00:00Z');
  const timers = []; const feeds = [];
  const store = createProblemStore({
    liveList: options => feeds.push(options), now: () => clock,
    setTimer: (fn, ms) => { timers.push({ fn, ms, live: true }); return timers.length; },
    clearTimer: id => { if (timers[id - 1]) timers[id - 1].live = false; },
    fetchVolumes: async context => { asked.push(context); return { permitted: true, items: [{ namespace: 'db', name: 'data', usedBytes: 97, capacityBytes: 100, availableBytes: 3 }] }; },
  });
  store.sync(['prod']); store.contextRendered('prod');
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.deepEqual(asked, ['prod']);
  feeds.find(f => f.resource === 'persistentvolumeclaims').onData([{ metadata: { name: 'data', namespace: 'db', creationTimestamp: '2026-05-01T10:00:00Z' }, status: { phase: 'Bound' } }]);
  for (const timer of [...timers]) if (timer.live && timer.ms === 1000) { timer.live = false; timer.fn(); }
  assert.equal(store.all()[0].title, 'Volume almost full');
  assert.equal(store.volume('prod', 'db', 'data').usedBytes, 97, 'the details of a prod claim can read it');
  assert.equal(store.volume('staging', 'db', 'data'), null);
  const poll = timers.find(t => t.live && t.ms === 60_000);
  assert.ok(poll, 'the next read is a minute away');
  store.sync([]);
  assert.equal(poll.live, false, 'closing the cluster stops the reads');
});

test('Secrets are watched for TLS ones only, and cert-manager Certificates when the cluster has them', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  assert.equal(h.feedFor('prod', 'secrets').fieldSelector, 'type=kubernetes.io/tls');
  assert.ok(!h.feeds.some(f => f.resource === 'certificates.cert-manager.io'));
});

test('a workload and the pods that explain it count as one incident, and a snooze of it outlives pod replacement', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const deployment = { metadata: { name: 'api', namespace: 'shop', creationTimestamp: '2026-05-01T10:00:00Z' }, spec: { replicas: 2 }, status: { replicas: 2, availableReplicas: 1, conditions: [{ type: 'Available', status: 'False', lastTransitionTime: '2026-05-01T11:00:00Z' }] } };
  const owned = name => { const pod = crashing(name); pod.metadata.ownerReferences = [{ kind: 'ReplicaSet', name: 'api-7c66c444db', controller: true }]; pod.metadata.labels = { 'pod-template-hash': '7c66c444db' }; return pod; };
  h.feedFor('prod', 'deployments').onData([deployment]);
  h.feedFor('prod', 'pods').onData([owned('api-7c66c444db-00000')]); h.flush();
  assert.equal(h.store.all().length, 2, 'two problems underneath');
  assert.deepEqual(h.store.countsFor('prod'), { critical: 1, warning: 0, info: 0 });
  assert.deepEqual(h.store.totals(), { critical: 1, warning: 0, info: 0 });
  h.store.snooze('prod|deployments|shop|api|unavailable');
  h.feedFor('prod', 'pods').onData([owned('api-7c66c444db-11111')]); h.flush();
  assert.deepEqual(h.store.all(), [], 'the replacement pod stays under the snoozed row');
});

test('idle WaitForFirstConsumer claims read the pods once per recompute, not once per claim (D-004)', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  let reads = 0;
  const pod = { metadata: { name: 'db-0', namespace: 'shop', creationTimestamp: '2026-05-01T10:00:00Z' }, status: { phase: 'Running' } };
  const podSpec = { volumes: [{ name: 'data', persistentVolumeClaim: { claimName: 'used' } }], containers: [{ name: 'db' }] };
  Object.defineProperty(pod, 'spec', { get: () => { reads++; return podSpec; }, enumerable: true });
  const claim = name => ({ metadata: { name, namespace: 'shop', creationTimestamp: '2026-05-01T10:00:00Z' }, spec: { storageClassName: 'wffc' }, status: { phase: 'Pending' } });
  h.feedFor('prod', 'storageclasses').onData([{ metadata: { name: 'wffc' }, volumeBindingMode: 'WaitForFirstConsumer' }]);
  h.feedFor('prod', 'pods').onData([pod]);
  h.feedFor('prod', 'persistentvolumeclaims').onData([claim('idle-1'), claim('idle-2'), claim('idle-3'), claim('idle-4'), claim('used')]);
  reads = 0; h.flush();
  assert.deepEqual(h.store.all().map(p => p.name), ['used'], 'a claim a pod uses and that is still Pending is listed; the idle ones are normal');
  assert.ok(reads <= 2, `the pod's spec was read ${reads} times for five claims`);
});

test('a refusal that pods were created after no longer names the cause of a workload that is down (D-009)', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const deployment = { metadata: { name: 'api', namespace: 'shop', uid: 'd-1', creationTimestamp: '2026-05-01T10:00:00Z' }, spec: { replicas: 2 }, status: { replicas: 2, availableReplicas: 0, conditions: [{ type: 'Available', status: 'False', lastTransitionTime: '2026-05-01T11:00:00Z' }] } };
  const refusal = time => ({ reason: 'FailedCreate', type: 'Warning', message: 'Error creating: pods "api-7c66c444db-x" is forbidden: exceeded quota: compute-quota', lastTimestamp: time, involvedObject: { kind: 'ReplicaSet', name: 'api-7c66c444db', namespace: 'shop' } });
  const pod = { ...crashing('api-7c66c444db-00000'), metadata: { name: 'api-7c66c444db-00000', namespace: 'shop', creationTimestamp: '2026-05-01T11:30:00Z', labels: { 'pod-template-hash': '7c66c444db' }, ownerReferences: [{ kind: 'ReplicaSet', name: 'api-7c66c444db', controller: true }] } };
  h.feedFor('prod', 'deployments').onData([deployment]);
  h.feedFor('prod', 'pods').onData([pod]);
  h.feedFor('prod', 'events').onData([refusal('2026-05-01T11:10:00Z')]); h.flush();
  const title = () => h.store.all().find(p => p.resource === 'deployments')?.title;
  assert.equal(title(), 'Fewer replicas than requested', 'the quota let a pod through at 11:30, so the 11:10 refusal is over');
  h.feedFor('prod', 'events').onData([refusal('2026-05-01T11:50:00Z')]); h.flush();
  assert.equal(title(), 'Pods cannot be created', 'a refusal after the newest pod still counts');
});

test('two causes of one workload are snoozed apart; snoozing every cause hides the workload row too', () => {
  const h = harness();
  h.store.sync(['prod']); h.store.contextRendered('prod');
  const deployment = { metadata: { name: 'api', namespace: 'shop', creationTimestamp: '2026-05-01T10:00:00Z' }, spec: { replicas: 3 }, status: { replicas: 3, availableReplicas: 1, conditions: [{ type: 'Available', status: 'False', lastTransitionTime: '2026-05-01T10:00:00Z' }] } };
  const owned = (name, reason) => ({ metadata: { name, namespace: 'shop', creationTimestamp: '2026-05-01T10:00:00Z', ownerReferences: [{ kind: 'ReplicaSet', name: 'api-7c66c444db', controller: true }], labels: { 'pod-template-hash': '7c66c444db' } },
    spec: { containers: [{ name: 'app', image: 'api:1' }] }, status: { phase: 'Pending', containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { waiting: { reason, message: 'x' } } }] } });
  h.feedFor('prod', 'deployments').onData([deployment]);
  h.feedFor('prod', 'pods').onData([owned('api-7c66c444db-00000', 'ImagePullBackOff'), owned('api-7c66c444db-00001', 'CreateContainerConfigError')]); h.flush();
  const rows = groupProblems(h.store.all());
  assert.equal(rows.length, 2, 'one row per cause');
  assert.notEqual(rows[0].id, rows[1].id, 'each cause has its own id');
  for (const member of rows[0].members) h.store.snooze(member.id);
  const left = groupProblems(h.store.all());
  assert.deepEqual(left.map(row => row.title), [rows[1].title], 'the other cause stays');
  assert.deepEqual(h.store.snoozed().map(row => [row.id, row.title, row.pods.length]), [[rows[0].id, rows[0].title, 1]], 'listed as the row that was snoozed');
  for (const member of left[0].members) h.store.snooze(member.id);
  assert.deepEqual(groupProblems(h.store.all()), [], 'no bare "N/M available" row comes back');
  // A replacement pod failing a snoozed way stays hidden.
  h.feedFor('prod', 'pods').onData([owned('api-7c66c444db-22222', 'ImagePullBackOff')]); h.flush();
  assert.deepEqual(groupProblems(h.store.all()), []);
  const [asleep] = h.store.snoozed();
  assert.equal(asleep.id, rows.find(row => /mage/.test(row.title)).id);
  h.store.wake(asleep);
  assert.deepEqual(groupProblems(h.store.all()).map(row => row.id), [asleep.id]);
  assert.deepEqual(h.store.snoozed(), [], 'no pod of it is left snoozed');
});

test('a cluster is ready for the Overview tile once every feed has answered and been counted, not before', () => {
  const h = harness();
  assert.equal(h.store.ready('prod'), false, 'no tab, no feeds');
  h.store.sync(['prod']); h.store.contextRendered('prod');
  assert.equal(h.store.ready('prod'), false, 'feeds open, nothing arrived: the tile says Loading…, not 0');
  h.feedFor('prod', 'events').onData([]);
  h.feedFor('prod', 'pods').onData([crashing('api')]);
  h.flush();
  assert.equal(h.store.ready('prod'), false, 'pods alone are not a complete reading: the count would climb as the other feeds arrive');
  const changes = h.changes();
  const rest = [...new Set(h.feeds.map(f => f.resource))].filter(r => !['events', 'pods', 'nodes'].includes(r));
  for (const resource of rest) h.feedFor('prod', resource).onData([]);
  h.feedFor('prod', 'nodes').onError({ status: 403, message: 'forbidden' });
  assert.equal(h.store.ready('prod'), false, 'not before the problems were computed from all of them');
  h.flush();
  assert.equal(h.store.ready('prod'), true, 'every feed answered, a refusal included');
  assert.ok(h.changes() > changes, 'becoming complete is a change, so the tile redraws');
  assert.deepEqual(h.store.countsFor('prod'), { critical: 1, warning: 0, info: 0 }, 'the tile and the Problems badge read the same counts');
  h.store.sync([]);
  assert.equal(h.store.ready('prod'), false, 'closing the last tab forgets it');
});
