import test from 'node:test';
import assert from 'node:assert/strict';
import { evaluate, counts, bySeverity, GRACE } from './problems-rules.js';

const NOW = Date.parse('2026-05-01T12:00:00Z');
const ago = ms => new Date(NOW - ms).toISOString();
const MIN = 60_000;
const ctx = (extra = {}) => ({ context: 'prod', now: NOW, ...extra });
const pod = (name, status, extra = {}) => ({ metadata: { name, namespace: 'shop', creationTimestamp: ago(60 * MIN), ...(extra.metadata || {}) }, spec: {}, status });
const rules = problems => problems.map(p => `${p.severity}:${p.title}`);

test('waiting reasons that never recover are critical', () => {
  for (const reason of ['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull', 'CreateContainerConfigError', 'InvalidImageName']) {
    const [problem] = evaluate('pods', [pod('api', { phase: 'Running', containerStatuses: [{ name: 'app', ready: false, restartCount: 1, state: { waiting: { reason, message: 'back-off 5m' } } }] })], ctx());
    // The kubelet's word unless the status says more: an image or a missing configuration has a plain title.
    const title = { CrashLoopBackOff: 'Crash loop: the container keeps exiting', ImagePullBackOff: 'Image cannot be pulled', ErrImagePull: 'Image cannot be pulled', InvalidImageName: 'Image cannot be pulled', CreateContainerConfigError: 'Configuration is missing' }[reason];
    assert.equal(problem.severity, 'critical'); assert.equal(problem.title, title, reason);
    assert.match(problem.detail, reason === 'CrashLoopBackOff' ? /^CrashLoopBackOff · app: back-off 5m/ : new RegExp(`^${reason} · `), 'the kubelet reason leads the second line, where the text filter finds it');
    assert.equal(problem.id, `prod|pods|shop|api|waiting-${reason}`);
  }
  assert.deepEqual(evaluate('pods', [pod('ok', { phase: 'Running', containerStatuses: [{ name: 'app', ready: true, state: { running: {} } }] })], ctx()), []);
  const creating = pod('new', { phase: 'Pending', containerStatuses: [{ name: 'app', state: { waiting: { reason: 'ContainerCreating' } } }] });
  creating.metadata.creationTimestamp = ago(MIN);
  assert.deepEqual(evaluate('pods', [creating], ctx()), []);
});

test('OOMKilled counts for an hour', () => {
  const killed = finished => pod('worker', { phase: 'Running', conditions: [{ type: 'Ready', status: 'True' }], containerStatuses: [{ name: 'w', ready: true, restartCount: 1, state: { running: {} }, lastState: { terminated: { reason: 'OOMKilled', exitCode: 137, finishedAt: finished } } }] });
  const [problem] = evaluate('pods', [killed(ago(30 * MIN))], ctx());
  assert.equal(problem.severity, 'warning'); assert.equal(problem.title, 'Was killed for using too much memory'); assert.match(problem.detail, /^OOMKilled · /); assert.equal(problem.since, ago(30 * MIN));
  assert.deepEqual(evaluate('pods', [killed(ago(61 * MIN))], ctx()), []);
});

test('many recent restarts warn, old or few do not', () => {
  const restarts = (count, finished) => pod('cron', { phase: 'Running', conditions: [{ type: 'Ready', status: 'True' }], containerStatuses: [{ name: 'c', ready: true, restartCount: count, state: { running: {} }, lastState: { terminated: { reason: 'Error', exitCode: 1, finishedAt: finished } } }] });
  assert.deepEqual(rules(evaluate('pods', [restarts(5, ago(10 * MIN))], ctx())), ['warning:5 restarts']);
  assert.deepEqual(evaluate('pods', [restarts(4, ago(10 * MIN))], ctx()), []);
  assert.deepEqual(evaluate('pods', [restarts(9, ago(2 * 60 * MIN))], ctx()), []);
});

test('pending pods: unschedulable is critical, other is a warning, both only after five minutes', () => {
  const pending = (age, conditions) => ({ metadata: { name: 'p', namespace: 'shop', creationTimestamp: ago(age) }, status: { phase: 'Pending', conditions } });
  const unschedulable = [{ type: 'PodScheduled', status: 'False', reason: 'Unschedulable', message: '0/3 nodes are available: 3 Insufficient cpu.' }];
  const [critical] = evaluate('pods', [pending(GRACE + MIN, unschedulable)], ctx());
  assert.equal(critical.severity, 'critical'); assert.equal(critical.title, 'Cannot be scheduled'); assert.match(critical.detail, /^Unschedulable · .*Insufficient cpu/);
  assert.deepEqual(rules(evaluate('pods', [pending(GRACE + MIN, [])], ctx())), ['warning:Pending']);
  assert.deepEqual(evaluate('pods', [pending(GRACE - MIN, unschedulable)], ctx()), []);
});

test('running but not ready for more than five minutes', () => {
  const unready = since => pod('web', { phase: 'Running', conditions: [{ type: 'Ready', status: 'False', lastTransitionTime: since, reason: 'ContainersNotReady' }], containerStatuses: [{ name: 'w', ready: false, restartCount: 0, state: { running: {} } }] });
  assert.deepEqual(rules(evaluate('pods', [unready(ago(6 * MIN))], ctx())), ['warning:Not ready']);
  assert.deepEqual(evaluate('pods', [unready(ago(2 * MIN))], ctx()), []);
});

test('failed pods warn unless a Job owns them, evicted pods are only information', () => {
  assert.deepEqual(rules(evaluate('pods', [pod('x', { phase: 'Failed', reason: 'Error' })], ctx())), ['warning:Failed']);
  assert.deepEqual(evaluate('pods', [pod('j', { phase: 'Failed' }, { metadata: { ownerReferences: [{ kind: 'Job', name: 'j' }] } })], ctx()), []);
  assert.deepEqual(rules(evaluate('pods', [pod('e', { phase: 'Failed', reason: 'Evicted', message: 'The node was low on resource: memory.' })], ctx())), ['info:Evicted']);
  assert.deepEqual(evaluate('pods', [{ ...pod('t', { phase: 'Failed' }), metadata: { name: 't', namespace: 'shop', deletionTimestamp: ago(MIN) } }], ctx()), []);
});

test('workloads with too few available replicas, with the time taken from the Available condition', () => {
  const deployment = (available, since) => ({ metadata: { name: 'api', namespace: 'shop' }, spec: { replicas: 3 }, status: { availableReplicas: available, conditions: [{ type: 'Available', status: 'False', lastTransitionTime: since }] } });
  const [problem] = evaluate('deployments', [deployment(1, ago(10 * MIN))], ctx());
  assert.equal(problem.severity, 'critical'); assert.equal(problem.title, 'Fewer replicas than requested'); assert.equal(problem.detail, '1/3 available'); assert.equal(problem.since, ago(10 * MIN));
  assert.deepEqual(evaluate('deployments', [deployment(1, ago(MIN))], ctx()), []);
  assert.deepEqual(evaluate('deployments', [deployment(3, ago(10 * MIN))], ctx()), []);
  assert.equal(evaluate('deployments', [{ metadata: { name: 'z' }, spec: { replicas: 0 }, status: {} }], ctx()).length, 0);
});

test('without a timestamp the first time the problem was seen starts the five minutes', () => {
  const sts = { metadata: { name: 'db', namespace: 'shop' }, spec: { replicas: 3 }, status: { readyReplicas: 2 } };
  const seen = {};
  const firstSeen = id => (seen[id] ??= NOW - 2 * MIN);
  assert.deepEqual(evaluate('statefulsets', [sts], ctx({ firstSeen })), []);
  seen['prod|statefulsets|shop|db|unavailable'] = NOW - 6 * MIN;
  assert.deepEqual(rules(evaluate('statefulsets', [sts], ctx({ firstSeen }))), ['critical:Fewer replicas than requested']);
  const ds = { metadata: { name: 'agent', namespace: 'kube-system' }, status: { desiredNumberScheduled: 4, numberAvailable: 3 } };
  assert.deepEqual(rules(evaluate('daemonsets', [ds], ctx({ firstSeen: () => NOW - 9 * MIN }))), ['critical:Fewer replicas than requested']);
});

// A rolling update has a few pods down for as long as it runs: 25 % of a Deployment by default, one pod of
// a StatefulSet or DaemonSet.
test('a rolling update within its own maxUnavailable is no problem; below it, stuck or finished it is', () => {
  const long = () => NOW - 20 * MIN;
  const deployment = (availableReplicas, available, progressing) => ({ metadata: { name: 'api', namespace: 'shop' }, spec: { replicas: 20 }, status: { updatedReplicas: 10, availableReplicas, conditions: [{ type: 'Available', status: available, lastTransitionTime: ago(20 * MIN) }, { type: 'Progressing', status: 'True', reason: progressing }] } });
  const rows = (resource, item, firstSeen = long) => rules(evaluate(resource, [item], ctx({ firstSeen })));
  assert.deepEqual(rows('deployments', deployment(15, 'True', 'ReplicaSetUpdated')), []);
  assert.deepEqual(rows('deployments', deployment(9, 'False', 'ReplicaSetUpdated')), ['critical:Fewer replicas than requested'], 'more pods are down than the rollout may take');
  assert.deepEqual(rows('deployments', deployment(15, 'True', 'NewReplicaSetAvailable')), ['critical:Fewer replicas than requested'], 'no rollout is running');

  const seen = {}; let clock = NOW;
  const at = (resource, item) => rules(evaluate(resource, [item], { ...ctx({ firstSeen: id => (seen[id] ??= clock) }), now: clock }));
  const agent = (updated, available, maxUnavailable) => ({ metadata: { name: 'agent', namespace: 'kube-system' }, spec: { updateStrategy: { type: 'RollingUpdate', rollingUpdate: { maxUnavailable } } }, status: { desiredNumberScheduled: 30, updatedNumberScheduled: updated, numberAvailable: available } });
  for (let updated = 3; updated < 30; updated += 3, clock += 4 * MIN) assert.deepEqual(at('daemonsets', agent(updated, 27, '10%')), [], `${updated} of 30 updated`);
  assert.deepEqual(at('daemonsets', agent(27, 26, '10%')), []);
  clock += 6 * MIN;
  assert.deepEqual(at('daemonsets', agent(27, 26, '10%')), ['critical:Fewer replicas than requested'], 'four are down, and 10 % of 30 is three');

  const kafka = (updated, updateRevision = 'kafka-b') => ({ metadata: { name: 'kafka', namespace: 'data' }, spec: { replicas: 5 }, status: { updatedReplicas: updated, readyReplicas: 4, availableReplicas: 4, currentRevision: 'kafka-a', updateRevision } });
  for (let updated = 1; updated <= 5; updated++, clock += 4 * MIN) assert.deepEqual(at('statefulsets', kafka(updated)), [], `broker ${updated} restarts`);
  clock += 2 * MIN;
  assert.deepEqual(at('statefulsets', kafka(5)), ['critical:Fewer replicas than requested'], 'the last one has not come back for six minutes');
});

test('a rollout past its progress deadline is critical at once', () => {
  const stuck = { metadata: { name: 'api', namespace: 'shop' }, spec: { replicas: 2 }, status: { availableReplicas: 2, conditions: [{ type: 'Progressing', status: 'False', reason: 'ProgressDeadlineExceeded', message: 'ReplicaSet "api-7" has timed out progressing.', lastUpdateTime: ago(MIN) }] } };
  const [problem] = evaluate('deployments', [stuck], ctx());
  assert.equal(problem.severity, 'critical'); assert.equal(problem.title, 'Rollout stuck'); assert.match(problem.detail, /timed out/);
});

test('failed jobs and pending claims', () => {
  const job = { metadata: { name: 'migrate', namespace: 'shop' }, status: { conditions: [{ type: 'Failed', status: 'True', reason: 'BackoffLimitExceeded', lastTransitionTime: ago(MIN) }] } };
  assert.deepEqual(rules(evaluate('jobs', [job], ctx())), ['warning:Job failed']);
  assert.deepEqual(evaluate('jobs', [{ metadata: { name: 'ok' }, status: { conditions: [{ type: 'Complete', status: 'True' }] } }], ctx()), []);
  const claim = age => ({ metadata: { name: 'data', namespace: 'shop', creationTimestamp: ago(age) }, status: { phase: 'Pending' } });
  assert.deepEqual(rules(evaluate('persistentvolumeclaims', [claim(10 * MIN)], ctx())), ['warning:Claim pending']);
  assert.deepEqual(evaluate('persistentvolumeclaims', [claim(MIN)], ctx()), []);
  assert.deepEqual(evaluate('persistentvolumeclaims', [{ metadata: { name: 'b' }, status: { phase: 'Bound' } }], ctx()), []);
});

test('nodes: not ready, pressure and cordoned', () => {
  const node = (conditions, spec = {}) => ({ metadata: { name: 'n1' }, spec, status: { conditions } });
  assert.deepEqual(rules(evaluate('nodes', [node([{ type: 'Ready', status: 'False', message: 'kubelet stopped posting' }])], ctx())), ['critical:Node not ready']);
  assert.deepEqual(rules(evaluate('nodes', [node([{ type: 'Ready', status: 'True' }, { type: 'MemoryPressure', status: 'True' }, { type: 'DiskPressure', status: 'False' }, { type: 'PIDPressure', status: 'True' }])], ctx())), ['critical:Memory pressure', 'critical:PID pressure']);
  assert.deepEqual(rules(evaluate('nodes', [node([{ type: 'Ready', status: 'True' }], { unschedulable: true })], ctx())), ['info:Cordoned']);
  assert.deepEqual(evaluate('nodes', [node([{ type: 'Ready', status: 'True' }])], ctx()), []);
  assert.deepEqual(rules(evaluate('nodes', [node([])], ctx())), ['critical:Node not ready']);
});

test('Argo CD applications', () => {
  const app = (sync, health) => ({ metadata: { name: 'shop', namespace: 'argocd' }, status: { sync: { status: sync }, health: { status: health } } });
  assert.deepEqual(rules(evaluate('applications.argoproj.io', [app('OutOfSync', 'Healthy')], ctx())), ['warning:Out of sync with its source']);
  assert.deepEqual(rules(evaluate('applications.argoproj.io', [app('Synced', 'Degraded')], ctx())), ['critical:Application is degraded']);
  assert.deepEqual(rules(evaluate('applications.argoproj.io', [app('Synced', 'Missing')], ctx())), ['critical:Resources are missing from the cluster']);
  assert.deepEqual(rules(evaluate('applications.argoproj.io', [app('Unknown', 'Unknown')], ctx())), ['info:Health is unknown', 'info:Sync state is unknown']);
  assert.deepEqual(evaluate('applications.argoproj.io', [app('Synced', 'Healthy')], ctx()), []);
  // U-006: an application that cannot read its repository says so on the second line of its rows.
  const broken = { ...app('Unknown', 'Missing'), status: { sync: { status: 'Unknown' }, health: { status: 'Missing' }, conditions: [{ type: 'ComparisonError', message: 'rpc error: code = Unknown desc = authentication required' }] } };
  const rows = evaluate('applications.argoproj.io', [broken], ctx());
  assert.deepEqual(rows.map(r => r.detail), ['Argo CD: Missing · ComparisonError: rpc error: code = Unknown desc = authentication required', 'Argo CD: sync Unknown · ComparisonError: rpc error: code = Unknown desc = authentication required']);
  // A message that already starts with its type is not prefixed twice.
  const prefixed = { ...broken, status: { ...broken.status, conditions: [{ type: 'ComparisonError', message: 'ComparisonError: rpc error: code = Unknown desc = authentication required' }] } };
  assert.equal(evaluate('applications.argoproj.io', [prefixed], ctx())[0].detail, 'Argo CD: Missing · ComparisonError: rpc error: code = Unknown desc = authentication required');
  // Argo CD's own health message still comes first; a condition that is not an error is not a cause.
  const said = { ...broken, status: { ...broken.status, health: { status: 'Missing', message: 'Deployment billing is missing' }, conditions: [{ type: 'SyncWindow', message: 'blocked' }] } };
  assert.deepEqual(evaluate('applications.argoproj.io', [said], ctx()).map(r => r.detail), ['Argo CD: Missing · Deployment billing is missing', 'Argo CD: sync Unknown']);
});

test('ids are stable and unknown resources or broken objects are ignored', () => {
  const crash = pod('api', { phase: 'Running', containerStatuses: [{ name: 'a', state: { waiting: { reason: 'CrashLoopBackOff' } } }] });
  const first = evaluate('pods', [crash], ctx())[0].id;
  assert.equal(first, evaluate('pods', [crash], ctx({ now: NOW + 60 * MIN }))[0].id);
  assert.notEqual(first, evaluate('pods', [crash], ctx({ context: 'staging' }))[0].id);
  assert.deepEqual(evaluate('secrets', [crash], ctx()), []);
  assert.deepEqual(evaluate('pods', [null, {}, crash], ctx()).length, 1);
});

test('ordering and counting', () => {
  const list = [{ severity: 'info', name: 'a' }, { severity: 'critical', name: 'z' }, { severity: 'warning', name: 'b' }, { severity: 'critical', name: 'a' }];
  assert.deepEqual(list.sort(bySeverity).map(p => `${p.severity}:${p.name}`), ['critical:a', 'critical:z', 'warning:b', 'info:a']);
  assert.deepEqual(counts(list), { critical: 2, warning: 1, info: 1 });
});

test('long pendings read as a duration, like the age column, not as thousands of minutes', () => {
  const DAY = 24 * 60 * MIN;
  const [p] = evaluate('pods', [{ metadata: { name: 'p', namespace: 'shop', creationTimestamp: ago(43 * DAY + 11 * 60 * MIN + 5 * MIN) }, status: { phase: 'Pending', conditions: [] } }], ctx());
  assert.equal(p.detail, 'Pending for 43d 11h');
  const [claim] = evaluate('persistentvolumeclaims', [{ metadata: { name: 'data', namespace: 'shop', creationTimestamp: ago(43 * DAY + 3 * MIN) }, status: { phase: 'Pending' } }], ctx());
  assert.equal(claim.detail, 'Not bound after 43d 3m');
  const [recent] = evaluate('pods', [{ metadata: { name: 'q', namespace: 'shop', creationTimestamp: ago(GRACE + 2 * MIN) }, status: { phase: 'Pending', conditions: [] } }], ctx());
  assert.equal(recent.detail, 'Pending for 7m');
});

test('containers the runtime cannot start are critical, as the Diagnosis says', () => {
  for (const [reason, message] of [['RunContainerError', 'failed to create containerd task: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: exec: "gunicorn": executable file not found in $PATH: unknown'], ['CreateContainerError', 'Error: container create failed: unable to start container process: exec: "/app/server": stat /app/server: no such file or directory']]) {
    const [problem] = evaluate('pods', [pod('api', { phase: 'Pending', containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { waiting: { reason, message } } }] })], ctx());
    assert.equal(problem?.severity, 'critical', reason); assert.equal(problem.title, 'The container cannot start', reason);
    assert.match(problem.detail, new RegExp(`^${reason} · `));
  }
});

test('a bound claim that is filling up warns at 85 % and is critical at 95 %, bytes or inodes', () => {
  const GB = 1e9;
  const claim = { metadata: { name: 'data-db-0', namespace: 'db', creationTimestamp: ago(60 * MIN) }, status: { phase: 'Bound' } };
  const usage = { 'db/data-db-0': { namespace: 'db', name: 'data-db-0', usedBytes: 46 * GB, capacityBytes: 50 * GB, availableBytes: 4 * GB, inodesUsed: 10, inodes: 1000, inodesFree: 990 } };
  const withUsage = extra => ctx({ volume: (ns, name) => usage[`${ns}/${name}`] || null, ...extra });
  const [warn] = evaluate('persistentvolumeclaims', [claim], withUsage());
  assert.equal(warn.severity, 'warning'); assert.equal(warn.title, 'Volume filling up'); assert.match(warn.detail, /^92% full/);
  Object.assign(usage['db/data-db-0'], { usedBytes: 48 * GB, availableBytes: 2 * GB });
  assert.equal(evaluate('persistentvolumeclaims', [claim], withUsage())[0].severity, 'critical');
  usage['db/data-db-0'] = { ...usage['db/data-db-0'], usedBytes: 1 * GB, inodesUsed: 960, inodesFree: 40 };
  assert.match(evaluate('persistentvolumeclaims', [claim], withUsage())[0].detail, /96% of its inodes/);
  assert.deepEqual(evaluate('persistentvolumeclaims', [claim], ctx()), [], 'no usage, no problem');
});

test('stuck deleting: pods after 10 minutes, namespaces and claims after 5', () => {
  const deleting = (minutes, extra = {}) => ({ deletionTimestamp: ago(minutes * MIN), ...extra });
  const pod = { metadata: { name: 'web-1', namespace: 'shop', creationTimestamp: ago(600 * MIN), deletionGracePeriodSeconds: 30, ...deleting(12) }, spec: { terminationGracePeriodSeconds: 30 }, status: { phase: 'Running' } };
  const [p] = evaluate('pods', [pod], ctx());
  assert.equal(p.title, 'Stuck deleting'); assert.equal(p.severity, 'warning');
  assert.match(p.detail, /^Deleting for 12m(?: \d+s)?, grace period 30 s/);
  assert.deepEqual(evaluate('pods', [{ ...pod, metadata: { ...pod.metadata, ...deleting(9) } }], ctx()), []);
  const ns = { metadata: { name: 'old-team', ...deleting(6) }, status: { phase: 'Terminating', conditions: [{ type: 'NamespaceContentRemaining', status: 'True', reason: 'SomeResourcesRemain', message: 'Some resources are remaining: persistentvolumeclaims. has 1 resource instances, pods. has 2 resource instances' }] } };
  const [n] = evaluate('namespaces', [ns], ctx());
  assert.equal(n.title, 'Namespace stuck terminating'); assert.match(n.detail, /Terminating for 6m.*Some resources are remaining/);
  assert.deepEqual(evaluate('namespaces', [{ ...ns, metadata: { ...ns.metadata, ...deleting(4) } }], ctx()), []);
  const pvc = { metadata: { name: 'data', namespace: 'shop', finalizers: ['kubernetes.io/pvc-protection'], ...deleting(7) }, status: { phase: 'Bound' } };
  const [c] = evaluate('persistentvolumeclaims', [pvc], ctx());
  assert.equal(c.title, 'Claim stuck deleting'); assert.match(c.detail, /kubernetes\.io\/pvc-protection/);
});

test('a CronJob that missed its last run is a warning; on time or suspended it is not', () => {
  const cron = (status, spec = {}) => ({ metadata: { name: 'report', namespace: 'jobs', creationTimestamp: ago(30 * 24 * 60 * MIN) }, spec: { schedule: '0 * * * *', ...spec }, status });
  const late = { ...ctx(), now: Date.parse('2026-05-01T12:07:00Z') };
  const [p] = evaluate('cronjobs', [cron({ lastScheduleTime: '2026-05-01T11:00:00Z' })], late);
  assert.equal(p.title, 'Missed its last run'); assert.equal(p.severity, 'warning'); assert.match(p.detail, /^A run was due 7m ago; the last one started 1h 7m ago$/);
  assert.deepEqual(evaluate('cronjobs', [cron({ lastScheduleTime: '2026-05-01T12:00:05Z' })], late), []);
  assert.deepEqual(evaluate('cronjobs', [cron({ lastScheduleTime: '2026-05-01T11:00:00Z' }, { suspend: true })], late), []);
});

test('a ResourceQuota at 90 % warns with what is left; at 100 % new pods will be refused', () => {
  const quota = (hard, used) => ({ metadata: { name: 'compute-quota', namespace: 'shop' }, spec: { hard }, status: { hard, used } });
  const [warn] = evaluate('resourcequotas', [quota({ 'limits.memory': '4Gi', 'requests.cpu': '8' }, { 'limits.memory': '3700Mi', 'requests.cpu': '2' })], ctx());
  assert.equal(warn.severity, 'warning'); assert.equal(warn.title, 'Quota almost used up');
  assert.match(warn.detail, /^limits\.memory: 90% used, 396 MiB left/);
  const [full] = evaluate('resourcequotas', [quota({ pods: '10', 'requests.cpu': '8' }, { pods: '10', 'requests.cpu': '7500m' })], ctx());
  assert.equal(full.severity, 'critical'); assert.equal(full.title, 'Quota used up');
  assert.match(full.detail, /^pods: 10 of 10 used: new pods will be refused/);
  assert.match(full.detail, /requests\.cpu: 93% used, 500m left/);
  const [claims] = evaluate('resourcequotas', [quota({ 'requests.storage': '100Gi' }, { 'requests.storage': '100Gi' })], ctx());
  assert.match(claims.detail, /new volume claims will be refused/);
  assert.deepEqual(evaluate('resourcequotas', [quota({ pods: '10' }, { pods: '8' })], ctx()), []);
});

test('TLS certificates: Secrets and cert-manager Certificates, and a Secret a Certificate owns is not reported twice', async () => {
  const { RESOURCE_OPTIONS } = await import('./problems-rules.js');
  assert.deepEqual(RESOURCE_OPTIONS.secrets, { fieldSelector: 'type=kubernetes.io/tls' }, 'only TLS Secrets are watched');
  const soon = new Date(NOW + 2 * 24 * 60 * MIN).toISOString();
  const secret = name => ({ metadata: { name, namespace: 'shop' }, type: 'kubernetes.io/tls', tlsCertificate: { notAfter: soon, dnsNames: ['shop.example.com'] } });
  const [p] = evaluate('secrets', [secret('shop-tls')], ctx());
  assert.equal(p.severity, 'critical'); assert.equal(p.title, 'Certificate expiring');
  assert.deepEqual(evaluate('secrets', [secret('api-tls')], ctx({ ownedByCertificate: (ns, name) => ns === 'shop' && name === 'api-tls' })), []);
  const cert = { metadata: { name: 'api', namespace: 'shop' }, spec: { secretName: 'api-tls', dnsNames: ['api.example.com'] }, status: { notAfter: soon, conditions: [{ type: 'Ready', status: 'True' }] } };
  const [c] = evaluate('certificates.cert-manager.io', [cert], ctx());
  assert.equal(c.severity, 'critical'); assert.equal(c.resource, 'certificates.cert-manager.io');
});

test('a Pending claim that waits for its first pod (WaitForFirstConsumer) is not a problem', () => {
  const pvc = { metadata: { name: 'data', namespace: 'shop', creationTimestamp: ago(60 * MIN) }, spec: {}, status: { phase: 'Pending' } };
  assert.equal(evaluate('persistentvolumeclaims', [pvc], ctx()).length, 1);
  assert.deepEqual(evaluate('persistentvolumeclaims', [pvc], ctx({ waitsForFirstConsumer: () => true })), []);
});

test('autoscalers: cannot read metrics, target missing, at maximum; resting at minimum is fine', () => {
  const hpa = conditions => ({ metadata: { name: 'web', namespace: 'shop' }, spec: { maxReplicas: 10 }, status: { conditions } });
  assert.equal(evaluate('horizontalpodautoscalers', [hpa([{ type: 'ScalingActive', status: 'False', message: 'the HPA was unable to compute the replica count: failed to get cpu utilization: missing request for cpu in container app of Pod web-1' }])], ctx())[0].title, 'Autoscaler cannot read metrics');
  assert.equal(evaluate('horizontalpodautoscalers', [hpa([{ type: 'AbleToScale', status: 'False', message: 'deployments/scale.apps "web" not found' }])], ctx())[0].title, 'Autoscaler target missing');
  assert.equal(evaluate('horizontalpodautoscalers', [hpa([{ type: 'ScalingLimited', status: 'True', reason: 'TooManyReplicas' }])], ctx())[0].detail, 'Wants more than maxReplicas (10)');
  assert.deepEqual(evaluate('horizontalpodautoscalers', [hpa([{ type: 'ScalingLimited', status: 'True', reason: 'TooFewReplicas' }])], ctx()), []);
  // Kubernetes switches an autoscaler off while its target has no replicas, and leaves the last ScalingLimited as it was.
  assert.deepEqual(evaluate('horizontalpodautoscalers', [hpa([{ type: 'AbleToScale', status: 'True', reason: 'SucceededGetScale' }, { type: 'ScalingActive', status: 'False', reason: 'ScalingDisabled', message: 'scaling is disabled since the replica count of the target is zero' }, { type: 'ScalingLimited', status: 'True', reason: 'TooManyReplicas', message: 'the desired replica count is more than the maximum replica count' }])], ctx()), [], 'a target scaled to zero on purpose');
});

test('every kind Problems watches has a singular display name', async () => {
  const { RESOURCES, kindLabel } = await import('./problems-rules.js');
  for (const resource of [...RESOURCES.filter(r => !['storageclasses', 'events'].includes(r)), 'cluster']) assert.ok(kindLabel(resource) && !/[a-z]s$/.test(kindLabel(resource)) && !kindLabel(resource).includes('.'), `${resource}: ${kindLabel(resource)}`);
  assert.equal(kindLabel('resourcequotas'), 'ResourceQuota');
  assert.equal(kindLabel('certificates.cert-manager.io'), 'Certificate');
});

test('a crash-looping pod row leads with the cause the Diagnosis gives, with the kubelet reason after it', () => {
  const crash = (lastState, waitingMessage = 'back-off 5m0s restarting failed container=app pod=api_shop(1234)') => pod('api', { phase: 'Running', containerStatuses: [{ name: 'app', ready: false, restartCount: 6, state: { waiting: { reason: 'CrashLoopBackOff', message: waitingMessage } }, lastState }] });
  const [oom] = evaluate('pods', [crash({ terminated: { exitCode: 137, reason: 'OOMKilled', finishedAt: ago(MIN) } })], ctx());
  assert.equal(oom.title, 'Out of memory, restarting'); assert.match(oom.detail, /^CrashLoopBackOff · Container app exited with code 137 \(OOMKilled\)/);
  assert.equal(oom.id, 'prod|pods|shop|api|waiting-CrashLoopBackOff', 'the id, and so a snooze, stays the same');
  const [start] = evaluate('pods', [crash({ terminated: { exitCode: 128, reason: 'StartError', message: 'failed to create containerd task: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: exec: "gunicorn": executable file not found in $PATH: unknown' } })], ctx());
  assert.equal(start.title, 'The container cannot start'); assert.match(start.detail, /^CrashLoopBackOff · .*gunicorn/);
  const [exit1] = evaluate('pods', [crash({ terminated: { exitCode: 1, reason: 'Error' } })], ctx());
  assert.equal(exit1.title, 'Crash loop: the container keeps exiting'); assert.match(exit1.detail, /^CrashLoopBackOff · Container app exited with code 1 \(Error\)/);
  const [image] = evaluate('pods', [pod('api', { phase: 'Pending', containerStatuses: [{ name: 'app', image: 'r.io/a:9', state: { waiting: { reason: 'ImagePullBackOff', message: 'Back-off pulling image "r.io/a:9": not found' } } }] })], ctx());
  assert.equal(image.title, 'Image cannot be pulled'); assert.match(image.detail, /^ImagePullBackOff · /);
});

test('a workload whose pods are refused says so, with the refusal in the Diagnosis\'s words', async () => {
  const { RESOURCE_OPTIONS } = await import('./problems-rules.js');
  assert.deepEqual(RESOURCE_OPTIONS.events, { fieldSelector: 'reason=FailedCreate' }, 'only FailedCreate events are watched');
  const deploy = { metadata: { name: 'web', namespace: 'shop', uid: 'd-1' }, spec: { replicas: 2 }, status: { availableReplicas: 0, conditions: [{ type: 'Available', status: 'False', lastTransitionTime: ago(30 * MIN) }] } };
  const event = message => ({ reason: 'FailedCreate', type: 'Warning', message, lastTimestamp: ago(MIN), involvedObject: { kind: 'ReplicaSet', name: 'web-5d8f7c9b8', namespace: 'shop' } });
  const withEvents = events => ctx({ failedCreate: (resource, item) => events });
  const [quota] = evaluate('deployments', [deploy], withEvents([event('Error creating: pods "web-5d8f7c9b8-x7k2p" is forbidden: exceeded quota: compute-quota, requested: limits.memory=1Gi, used: limits.memory=4Gi, limited: limits.memory=4Gi')]));
  assert.equal(quota.title, 'Pods cannot be created'); assert.equal(quota.detail, '0/2 available · exceeded quota: compute-quota');
  const reasons = [
    ['Error creating: pods "web-x" is forbidden: violates PodSecurity "restricted:latest": allowPrivilegeEscalation != false', 'violates Pod Security "restricted:latest"'],
    ['Error creating: admission webhook "validate.kyverno.svc-fail" denied the request: policy require-labels', 'admission webhook "validate.kyverno.svc-fail" denied the request'],
    ['Error creating: pods "web-x" is forbidden: error looking up service account shop/app: serviceaccount "app" not found', 'ServiceAccount "app" not found'],
    ['Error creating: pods "web-x" is forbidden: maximum cpu usage per Container is 2, but limit is 4', 'maximum cpu usage per Container is 2, but limit is 4'],
  ];
  for (const [message, short] of reasons) assert.equal(evaluate('deployments', [deploy], withEvents([event(message)]))[0].detail, `0/2 available · ${short}`);
  assert.equal(evaluate('deployments', [deploy], ctx())[0].title, 'Fewer replicas than requested', 'without such an event the row stays as it was');
});

test('a preempted pod row says it was removed for a higher-priority pod', () => {
  const [p] = evaluate('pods', [pod('batch-1', { phase: 'Failed', conditions: [{ type: 'DisruptionTarget', status: 'True', reason: 'PreemptionByScheduler', message: 'default-scheduler: preempting to accommodate a higher priority pod' }], containerStatuses: [{ name: 'work', state: { terminated: { exitCode: 137, reason: 'Error' } } }] })], ctx());
  assert.equal(p.title, 'Removed for a higher-priority pod'); assert.equal(p.detail, 'default-scheduler: preempting to accommodate a higher priority pod');
});

test('pods marked not ready because their node is not ready say so', () => {
  const stranded = pod('stranded-1', { phase: 'Running', conditions: [{ type: 'Ready', status: 'False', reason: 'NodeNotReady', lastTransitionTime: ago(10 * MIN) }] });
  stranded.spec.nodeName = 'node-down';
  const [p] = evaluate('pods', [stranded], ctx());
  assert.equal(p.title, 'Its node is not ready'); assert.match(p.detail, /^node-down is not ready/);
});

test('a Problems title is the title of the Diagnosis card it opens', async () => {
  const { diagnosePod } = await import('./diagnose.js');
  const cases = [
    pod('crash', { phase: 'Running', containerStatuses: [{ name: 'app', restartCount: 3, state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 5m0s' } } }] }),
    pod('pending', { phase: 'Pending', conditions: [{ type: 'PodScheduled', status: 'False', reason: 'Unschedulable', message: '0/3 nodes are available: 3 Insufficient cpu.' }] }, { metadata: { name: 'pending', namespace: 'shop', creationTimestamp: ago(20 * MIN) } }),
    pod('oom', { phase: 'Running', conditions: [{ type: 'Ready', status: 'True' }], containerStatuses: [{ name: 'w', ready: true, restartCount: 1, state: { running: {} }, lastState: { terminated: { reason: 'OOMKilled', exitCode: 137, finishedAt: ago(10 * MIN) } } }] }),
  ];
  for (const item of cases) {
    const [row] = evaluate('pods', [item], ctx());
    const titles = diagnosePod(item, { now: NOW, nodes: [] }).map(finding => finding.title);
    assert.ok(titles.includes(row.title), `${item.metadata.name}: "${row.title}" is not among the Diagnosis titles ${JSON.stringify(titles)}`);
  }
});
