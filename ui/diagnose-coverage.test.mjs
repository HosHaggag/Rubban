// The failures the Diagnosis explains beyond crash loops, pulls and scheduling. Every fixture message
// is text Kubernetes, the kubelet or the container runtime really reports.
import test from 'node:test';
import assert from 'node:assert/strict';
import { diagnosePod } from './diagnose.js';

const NOW = Date.parse('2026-11-06T14:00:00Z');
const at = s => new Date(NOW - s * 1000).toISOString();
const creating = (extra = {}) => ({ metadata: { name: 'web-1', namespace: 'shop' }, spec: { restartPolicy: 'Always', containers: [{ name: 'app', image: 'r.io/web:1' }], ...extra.spec }, status: { phase: 'Pending', conditions: [{ type: 'PodScheduled', status: 'True' }], containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { waiting: { reason: 'ContainerCreating' } } }], ...extra.status } });
const event = (reason, message, s = 30, type = 'Warning') => ({ type, reason, message, lastTimestamp: at(s) });

test('volumes: a missing ConfigMap or Secret behind a volume is named', () => {
  const [f] = diagnosePod(creating(), { events: [event('FailedMount', 'MountVolume.SetUp failed for volume "config" : configmap "app-config" not found')], now: NOW });
  assert.equal(f.code, 'volume'); assert.equal(f.tone, 'bad');
  assert.match(f.title, /volume cannot be mounted/i);
  assert.match(f.hints[0], /Create the configmap `app-config`/);
  assert.deepEqual(f.actions, ['events', 'yaml']);
});

test('volumes: a disk attached to another node (ReadWriteOnce) is explained', () => {
  const [f] = diagnosePod(creating(), { events: [event('FailedAttachVolume', 'Multi-Attach error for volume "pvc-3f2a9c1e-5b7d-4a8e-9c3f-1d2e3f4a5b6c" Volume is already exclusively attached to one node and can\'t be attached to another')], now: NOW });
  assert.equal(f.code, 'volume');
  assert.match(f.hints[0], /attached to another node/);
  assert.match(f.hints[0], /ReadWriteOnce/);
});

test('volumes: a mount that times out says which volumes and points to the attach events', () => {
  const [f] = diagnosePod(creating(), { events: [event('FailedMount', 'Unable to attach or mount volumes: unmounted volumes=[data], unattached volumes=[data kube-api-access-x2v7k]: timed out waiting for the condition')], now: NOW });
  assert.equal(f.code, 'volume');
  assert.match(f.text, /unmounted volumes=\[data\]/);
  assert.match(f.hints[0], /storage driver/);
});

test('sandbox: the pod network failing to come up is not called "Starting"', () => {
  const [f] = diagnosePod(creating(), { events: [event('FailedCreatePodSandBox', 'Failed to create pod sandbox: rpc error: code = Unknown desc = failed to setup network for sandbox "8c1b9f": plugin type="calico" failed (add): error getting ClusterInformation: connection is unauthorized: Unauthorized')], now: NOW });
  assert.equal(f.code, 'sandbox'); assert.equal(f.tone, 'bad');
  assert.match(f.title, /network/i);
  assert.match(f.hints[0], /network plugin \(CNI\)/);
});

test('sandbox: running out of pod IP addresses is said in those words', () => {
  const [f] = diagnosePod(creating(), { events: [event('FailedCreatePodSandBox', 'Failed to create pod sandbox: rpc error: code = Unknown desc = failed to setup network for sandbox "f00d": plugin type="bridge" failed (add): failed to allocate for range 0: no IP addresses available in range set: 10.244.1.1-10.244.1.254')], now: NOW });
  assert.match(f.hints[0], /no free pod IP addresses/);
});

test('an old volume event that was followed by a successful mount does not count', () => {
  const events = [event('FailedMount', 'MountVolume.SetUp failed for volume "config" : configmap "app-config" not found', 300), event('Pulling', 'Pulling image "r.io/web:1"', 10, 'Normal')];
  const [f] = diagnosePod(creating(), { events, now: NOW });
  assert.equal(f.code, 'starting');
});

const running = (cs, extra = {}) => ({ metadata: { name: 'web-1', namespace: 'shop' }, spec: { restartPolicy: 'Always', containers: [{ name: 'app', image: 'r.io/web:1' }] }, status: { phase: 'Running', conditions: [{ type: 'PodScheduled', status: 'True' }], containerStatuses: [{ name: 'app', ready: false, restartCount: 4, ...cs }], ...extra } });
const OCI = 'failed to create containerd task: failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: ';

test('start: a command that is not on the PATH is named, not "exited with code 128"', () => {
  const [f] = diagnosePod(running({ state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 1m20s restarting failed container=app pod=web-1_shop(4f1c)' } }, lastState: { terminated: { exitCode: 128, reason: 'StartError', message: OCI + 'exec: "gunicorn": executable file not found in $PATH: unknown', finishedAt: at(40) } } }), { now: NOW });
  assert.equal(f.code, 'start'); assert.equal(f.tone, 'bad');
  assert.match(f.title, /cannot start/);
  assert.match(f.hints[0], /`gunicorn` is not on the PATH/);
  assert.match(f.text, /restarted 4 times/);
});

test('start: a missing file and a file that cannot be executed get their own advice', () => {
  const hint = message => diagnosePod(running({ state: { waiting: { reason: 'RunContainerError', message: OCI + message } } }), { now: NOW })[0].hints[0];
  assert.match(hint('exec: "/app/server": stat /app/server: no such file or directory: unknown'), /`\/app\/server` does not exist in the image/);
  assert.match(hint('exec: "/entrypoint.sh": permission denied: unknown'), /`\/entrypoint\.sh` exists but cannot be executed/);
});

test('start: CreateContainerError about the command is not reported as missing configuration', () => {
  const [f] = diagnosePod(running({ restartCount: 0, state: { waiting: { reason: 'CreateContainerError', message: 'Error: container create failed: ' + OCI.replace('failed to create containerd task: failed to create shim task: OCI runtime create failed: ', '') + 'exec: "/app/server": stat /app/server: no such file or directory' } } }), { now: NOW });
  assert.equal(f.code, 'start');
});

test('start: an image built for another CPU is said in those words', () => {
  const [f] = diagnosePod(running({ state: { waiting: { reason: 'CrashLoopBackOff' } }, lastState: { terminated: { exitCode: 255, reason: 'Error', message: 'exec /usr/local/bin/app: exec format error' } } }), { now: NOW });
  assert.equal(f.code, 'start');
  assert.match(f.hints[0], /another CPU architecture/);
});

test('init: an init container that never finishes is the reason the pod waits', () => {
  const pod = creating({ status: { initContainerStatuses: [{ name: 'wait-for-db', ready: false, restartCount: 0, state: { running: { startedAt: at(1200) } } }], containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { waiting: { reason: 'PodInitializing' } } }] } });
  pod.spec.initContainers = [{ name: 'wait-for-db', image: 'busybox:1.36' }];
  const [f] = diagnosePod(pod, { events: [event('Started', 'Started container wait-for-db', 1190, 'Normal')], now: NOW });
  assert.equal(f.code, 'init-running'); assert.equal(f.container, 'wait-for-db');
  assert.match(f.text, /Init container wait-for-db has been running for 20 min/);
  assert.deepEqual(f.actions, ['logs', 'events']);
});

test('liveness: a crash loop caused by the liveness probe says so first', () => {
  const events = [event('Unhealthy', 'Liveness probe failed: HTTP probe failed with statuscode: 500', 50), event('Killing', 'Container app failed liveness probe, will be restarted', 45, 'Normal')];
  const [f] = diagnosePod(running({ state: { waiting: { reason: 'CrashLoopBackOff' } }, lastState: { terminated: { exitCode: 137, reason: 'Error', finishedAt: at(44) } } }), { events, now: NOW });
  assert.equal(f.code, 'crashloop');
  assert.match(f.hints[0], /liveness probe failed/);
  assert.match(f.hints[0], /statuscode: 500/);
});

test('preemption: a pod removed for a higher-priority pod is explained', () => {
  // As the API serves it: the killed container's status is there too (exit 137), and must not turn
  // the diagnosis into a crash loop.
  const pod = { metadata: { name: 'batch-1', namespace: 'jobs' }, spec: { restartPolicy: 'Always', containers: [{ name: 'work' }] }, status: { phase: 'Failed', conditions: [{ type: 'DisruptionTarget', status: 'True', reason: 'PreemptionByScheduler', message: 'default-scheduler: preempting to accommodate a higher priority pod' }], containerStatuses: [{ name: 'work', ready: false, restartCount: 0, state: { terminated: { exitCode: 137, reason: 'Error', finishedAt: at(60) } } }] } };
  const [f] = diagnosePod(pod, { events: [event('Preempted', 'Preempted by pod 8d0b3c2e-1f4a-4b6c-9d7e-2a3b4c5d6e7f on node node-3', 60, 'Normal')], now: NOW });
  assert.equal(f.code, 'preempted');
  assert.match(f.title, /higher-priority pod/);
  assert.match(f.text, /Preempted by pod .* on node node-3/);
  assert.deepEqual(diagnosePod(pod, { now: NOW }).map(x => x.code), ['preempted'], 'nothing about crash loops or exit codes');
});

// A pod in phase Failed is final: nothing starts its containers again, whatever its restartPolicy. The
// reasons and messages are the kubelet's.
const ended = (reason, message, { exitCode = 137, spec = {}, owned = true } = {}) => ({ metadata: { name: 'web-1', namespace: 'shop', ...(owned ? { ownerReferences: [{ kind: 'ReplicaSet', name: 'web-5d8f7c9b8', controller: true }] } : {}) }, spec: { nodeName: 'spot-1', restartPolicy: 'Always', containers: [{ name: 'app' }], ...spec },
  status: { phase: 'Failed', ...(reason ? { reason, message } : {}), containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { terminated: { exitCode, reason: 'Error', finishedAt: at(7200) } } }] } });

test('a pod its node ended is no crash loop: the Diagnosis says what ended it and that it is replaced', () => {
  for (const [reason, message, exitCode] of [['Terminated', 'Pod was terminated in response to imminent node shutdown.', 143], ['Terminated', 'Pod was terminated in response to imminent node shutdown.', 137], ['NodeShutdown', 'Pod was rejected as the node is shutting down.', 143]]) {
    const findings = diagnosePod(ended(reason, message, { exitCode }), { now: NOW });
    assert.deepEqual(findings.map(f => f.code), ['node-shutdown'], `${reason}, exit ${exitCode}`);
    assert.equal(findings[0].text, message);
    assert.match(findings[0].hints[0], /not started again.*controller creates a replacement/);
    assert.deepEqual(findings[0].actions, ['events'], 'there is no crashed run to read');
  }
  const [deadline, ...none] = diagnosePod(ended('DeadlineExceeded', 'Pod was active on the node longer than the specified deadline', { spec: { activeDeadlineSeconds: 600 } }), { now: NOW });
  assert.equal(deadline.code, 'pod-deadline'); assert.deepEqual(none, []);
  assert.match(deadline.text, /longer than the specified deadline \(activeDeadlineSeconds: 600 s\)/);
  assert.deepEqual(diagnosePod(ended('Evicted', 'The node was low on resource: memory.'), { now: NOW }).map(f => f.code), ['evicted'], 'and nothing about its exit code');
  // Any other reason is said in Kubernetes's words; a pod without a controller is not replaced.
  const [refused] = diagnosePod(ended('UnexpectedAdmissionError', 'Pod was rejected: Allocate failed due to no healthy devices present', { owned: false }), { now: NOW });
  assert.equal(refused.code, 'ended'); assert.match(refused.text, /^UnexpectedAdmissionError: Pod was rejected/); assert.match(refused.hints[0], /nothing replaces it/);
  const [bare] = diagnosePod(ended('', '', { exitCode: 1 }), { now: NOW });
  assert.equal(bare.code, 'ended'); assert.match(bare.text, /Container app exited with code 1 \(Error\)/);
});

test('containers that fail by themselves are explained as before: restarting, between restarts, or not restarted by policy', () => {
  const between = { ...ended('', '', { exitCode: 1 }) }; between.status = { ...between.status, phase: 'Running' };
  assert.deepEqual(diagnosePod(between, { now: NOW }).map(f => f.code), ['crashloop']);
  assert.deepEqual(diagnosePod(ended('', '', { exitCode: 1, spec: { restartPolicy: 'Never' } }), { now: NOW }).map(f => f.code), ['failed']);
  // A Job's pod that the node ended did not fail by itself either.
  assert.deepEqual(diagnosePod(ended('Terminated', 'Pod was terminated in response to imminent node shutdown.', { exitCode: 143, spec: { restartPolicy: 'Never' } }), { now: NOW }).map(f => f.code), ['node-shutdown']);
});

import { diagnoseWorkload } from './diagnose.js';

const deployment = { metadata: { name: 'web', namespace: 'shop', uid: 'd-1' }, spec: { replicas: 3 }, status: {} };
const rsEvent = (reason, message, s = 20) => ({ type: reason === 'FailedCreate' ? 'Warning' : 'Normal', reason, message, lastTimestamp: at(s), involvedObject: { kind: 'ReplicaSet', name: 'web-5d8f7c9b8', namespace: 'shop' } });

test('workloads: a used-up ResourceQuota that refuses the pods is named', () => {
  const [f] = diagnoseWorkload('deployments', deployment, { events: [rsEvent('FailedCreate', 'Error creating: pods "web-5d8f7c9b8-x7k2p" is forbidden: exceeded quota: compute-quota, requested: limits.memory=1Gi, used: limits.memory=4Gi, limited: limits.memory=4Gi')], now: NOW });
  assert.equal(f.code, 'failed-create'); assert.equal(f.tone, 'bad'); assert.equal(f.quota, 'compute-quota', 'the view links to it');
  assert.match(f.title, /Pods cannot be created/);
  assert.match(f.hints[0], /ResourceQuota `compute-quota` is used up: requested limits\.memory=1Gi, used limits\.memory=4Gi, limited limits\.memory=4Gi/);
});

test('workloads: Pod Security, admission webhooks and missing service accounts', () => {
  const hint = message => diagnoseWorkload('deployments', deployment, { events: [rsEvent('FailedCreate', message)], now: NOW })[0].hints[0];
  assert.match(hint('Error creating: pods "web-5d8f7c9b8-x2" is forbidden: violates PodSecurity "restricted:latest": allowPrivilegeEscalation != false (container "app" must set securityContext.allowPrivilegeEscalation=false)'), /Pod Security level `restricted:latest`.*allowPrivilegeEscalation/);
  assert.match(hint('Error creating: admission webhook "validate.kyverno.svc-fail" denied the request: policy Deployment/shop/web for resource violation: require-labels: label team is required'), /webhook `validate\.kyverno\.svc-fail` refused the pods: policy/);
  assert.match(hint('Error creating: pods "web-5d8f7c9b8-" is forbidden: error looking up service account shop/app: serviceaccount "app" not found'), /ServiceAccount `app` does not exist/);
  assert.match(hint('Error creating: pods "web-5d8f7c9b8-q" is forbidden: maximum cpu usage per Container is 2, but limit is 4'), /LimitRange/);
});

test('workloads: a FailedCreate that was followed by a successful create does not count, nor events of other ReplicaSets', () => {
  assert.deepEqual(diagnoseWorkload('deployments', deployment, { events: [rsEvent('FailedCreate', 'Error creating: x exceeded quota: q, requested: cpu=1', 60), rsEvent('SuccessfulCreate', 'Created pod: web-5d8f7c9b8-abcde', 10)], now: NOW }), []);
  const other = { ...rsEvent('FailedCreate', 'Error creating: exceeded quota: q, requested: cpu=1'), involvedObject: { kind: 'ReplicaSet', name: 'web-api-6c9d8f7b5' } };
  assert.deepEqual(diagnoseWorkload('deployments', deployment, { events: [other], now: NOW }), []);
});

test('jobs: past the backoff limit or the deadline', () => {
  const job = (reason, message, spec = {}) => ({ metadata: { name: 'report', namespace: 'jobs', uid: 'j-1' }, spec: { backoffLimit: 4, ...spec }, status: { failed: 5, conditions: [{ type: 'Failed', status: 'True', reason, message }] } });
  const [backoff] = diagnoseWorkload('jobs', job('BackoffLimitExceeded', 'Job has reached the specified backoff limit'), { now: NOW });
  assert.equal(backoff.code, 'job-backoff');
  assert.match(backoff.text, /5 pods failed; the backoff limit is 4/);
  assert.deepEqual(backoff.actions, ['logs', 'events']);
  const [deadline] = diagnoseWorkload('jobs', job('DeadlineExceeded', 'Job was active longer than specified deadline', { activeDeadlineSeconds: 600 }), { now: NOW });
  assert.equal(deadline.code, 'job-deadline');
  assert.match(deadline.text, /600 s/);
});

test('scheduling: the scheduler\'s reasons are listed one per line, with the change that helps most', () => {
  const pending = { metadata: { name: 'web-1', namespace: 'shop' }, spec: { containers: [{ name: 'app', resources: { requests: { cpu: '500m' } } }] }, status: { phase: 'Pending', conditions: [{ type: 'PodScheduled', status: 'False', reason: 'Unschedulable', message: '0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 4 Insufficient cpu. preemption: 0/5 nodes are available: 1 Preemption is not helpful for scheduling, 4 No preemption victims found for incoming pod.' }] } };
  const nodes = [{ status: { allocatable: { cpu: '4', memory: '16Gi' } } }];
  const [f] = diagnosePod(pending, { nodes, now: NOW });
  assert.equal(f.code, 'unschedulable');
  assert.deepEqual(f.hints, ['4 of 5 nodes: not enough free CPU for its requests', '1 of 5 nodes: a taint it does not tolerate (node-role.kubernetes.io/control-plane)', 'The biggest group (4 of 5 nodes): Lower its CPU request, free CPU (scale something down) or add nodes. The other nodes have other reasons, listed above.']);
});

test('a pod on a node that stopped reporting leads with the node, not with readiness advice', () => {
  const stranded = { metadata: { name: 'stranded-6b7c8d9f5-x2k9p', namespace: 'incidents' }, spec: { nodeName: 'node-down', restartPolicy: 'Always', containers: [{ name: 'app', readinessProbe: { httpGet: { path: '/ready', port: 8080 } }, ports: [{ containerPort: 8080 }] }], tolerations: [{ key: 'node.kubernetes.io/unreachable', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 300 }] },
    status: { phase: 'Running', conditions: [{ type: 'Ready', status: 'False', reason: 'NodeNotReady', lastTransitionTime: at(600) }], containerStatuses: [{ name: 'app', ready: false, restartCount: 0, state: { running: { startedAt: at(7200) } } }] } };
  const node = { metadata: { name: 'node-down' }, status: { conditions: [{ type: 'Ready', status: 'Unknown', reason: 'NodeStatusUnknown', message: 'Kubelet stopped posting node status.', lastTransitionTime: at(1440) }] } };
  const findings = diagnosePod(stranded, { nodes: [node], now: NOW });
  assert.deepEqual(findings.map(f => f.code), ['pod-node-down']);
  const [f] = findings;
  assert.equal(f.title, 'Its node node-down stopped reporting');
  assert.match(f.text, /Kubelet stopped posting node status\. \(24 min ago\)/);
  // 24 minutes down with a toleration of 300 s: due 19 minutes ago, and why it may still be listed.
  assert.equal(f.hints[0], 'The app may still be running there, but nothing reaches it. Pods tolerate an unreachable node for 300 s, which ran out 19 min ago, so they should have been evicted by now. A node that cannot report cannot confirm the deletion: evicted pods stay listed as Terminating until the node returns or they are force-deleted.');
  assert.equal(f.open.resource, 'nodes'); assert.equal(f.open.item, node);
  // Without the node object the pod's own condition still says it.
  assert.equal(diagnosePod(stranded, { now: NOW })[0].code, 'pod-node-down');
});

test('a pod on a node that is down: when it is evicted follows its own tolerationSeconds and the node\'s taint', () => {
  const pod = seconds => ({ metadata: { name: 'web-1', namespace: 'shop' }, spec: { nodeName: 'node-down', containers: [{ name: 'app' }], tolerations: [{ key: 'node.kubernetes.io/unreachable', operator: 'Exists', effect: 'NoExecute', ...(seconds === undefined ? {} : { tolerationSeconds: seconds }) }] },
    status: { phase: 'Running', conditions: [{ type: 'Ready', status: 'False', reason: 'NodeNotReady', lastTransitionTime: at(120) }] } });
  // The NoExecute taint was added 2 minutes ago; the Ready condition's own time is older and loses.
  const node = { metadata: { name: 'node-down' }, spec: { taints: [{ key: 'node.kubernetes.io/unreachable', effect: 'NoExecute', timeAdded: at(120) }] }, status: { conditions: [{ type: 'Ready', status: 'Unknown', message: 'Kubelet stopped posting node status.', lastTransitionTime: at(600) }] } };
  const hint = seconds => diagnosePod(pod(seconds), { nodes: [node], now: NOW })[0].hints[0];
  assert.match(hint(300), /Pods tolerate an unreachable node for 300 s: they are evicted in about 3 min, and their controller creates replacements on other nodes\.$/);
  assert.match(hint(60), /for 60 s, which ran out 60 s ago, so they should have been evicted by now\. A node that cannot report/);
  assert.match(hint(undefined), /tolerate an unreachable node with no time limit, so they are not evicted: they stay until the node returns\.$/);
  // A node that reports not ready can confirm the deletion: no Terminating explanation.
  const notReady = { metadata: { name: 'node-down' }, status: { conditions: [{ type: 'Ready', status: 'False', reason: 'KubeletNotReady', message: 'PLEG is not healthy', lastTransitionTime: at(900) }] } };
  const plain = { ...pod(60), spec: { ...pod(60).spec, tolerations: [{ key: 'node.kubernetes.io/not-ready', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 300 }] } };
  assert.match(diagnosePod(plain, { nodes: [notReady], now: NOW })[0].hints[0], /tolerate a node that is not ready for 300 s, which ran out 10 min ago, so they should have been evicted by now\.$/);
});

test('workloads: a refusal of a same-named ReplicaSet in another namespace is not this one\'s (D-008)', () => {
  const elsewhere = { ...rsEvent('FailedCreate', 'Error creating: pods "web-5d8f7c9b8-x7k2p" is forbidden: exceeded quota: compute-quota'), involvedObject: { kind: 'ReplicaSet', name: 'web-5d8f7c9b8', namespace: 'staging' } };
  assert.deepEqual(diagnoseWorkload('deployments', deployment, { events: [elsewhere], now: NOW }), []);
  const noNamespace = { ...elsewhere, involvedObject: { kind: 'ReplicaSet', name: 'web-5d8f7c9b8' }, metadata: { namespace: 'staging' } };
  assert.deepEqual(diagnoseWorkload('deployments', deployment, { events: [noNamespace], now: NOW }), [], 'the event\'s own namespace counts when the reference has none');
  assert.equal(diagnoseWorkload('deployments', deployment, { events: [{ ...elsewhere, involvedObject: { ...elsewhere.involvedObject, namespace: 'shop' } }], now: NOW })[0]?.code, 'failed-create');
});
