import test from 'node:test';
import assert from 'node:assert/strict';
import { resourceForKindIn, kindOf, controllerOf, podRestarts, podReady, containerState, nodeRoles, isControlPlane, nodeCondition, hpaMetrics, conditionMarks, eventsOf } from './kinds-core.js';

test('kinds map to the resources they are served under', () => {
  const discovery = [{ name: 'certificates', kind: 'Certificate', group: 'cert-manager.io' }, { name: 'applications', kind: 'Application', group: 'argoproj.io' }, { name: 'widgets', kind: 'Widget', group: '' }];
  assert.equal(resourceForKindIn(discovery, 'Deployment', 'apps/v1'), 'deployments');
  assert.equal(resourceForKindIn(discovery, 'Pod', 'v1'), 'pods');
  assert.equal(resourceForKindIn(discovery, 'Certificate', 'cert-manager.io/v1'), 'certificates.cert-manager.io');
  assert.equal(resourceForKindIn(discovery, 'Widget', 'v1'), 'widgets');
  // A custom kind that shares a built-in name stays the custom one.
  assert.equal(resourceForKindIn([{ name: 'ingresses', kind: 'Ingress', group: 'example.io' }], 'Ingress', 'example.io/v1'), 'ingresses.example.io');
  assert.equal(resourceForKindIn([], 'Gizmo', 'toys.example/v1'), 'gizmos.toys.example');
  assert.equal(resourceForKindIn(undefined, 'Service'), 'services');
  assert.equal(kindOf('statefulsets'), 'StatefulSet');
  assert.equal(kindOf('verticalpodautoscalers.autoscaling.k8s.io'), 'VerticalPodAutoscaler');
  assert.equal(kindOf('nope'), '');
});

test('the controller is the owner marked controller, else the first owner', () => {
  assert.equal(controllerOf({ metadata: { ownerReferences: [{ kind: 'A' }, { kind: 'B', controller: true }] } }).kind, 'B');
  assert.equal(controllerOf({ metadata: { ownerReferences: [{ kind: 'A' }] } }).kind, 'A');
  assert.equal(controllerOf({ metadata: {} }), null);
});

test('pod restarts and readiness count containers, not init containers', () => {
  const pod = { spec: { containers: [{ name: 'a' }, { name: 'b' }, { name: 'c' }] }, status: { containerStatuses: [{ ready: true, restartCount: 2 }, { ready: false, restartCount: 5 }], initContainerStatuses: [{ restartCount: 9 }] } };
  assert.equal(podRestarts(pod), 7);
  assert.equal(podReady(pod), '1/3');
  assert.equal(podReady({ status: { containerStatuses: [{ ready: true }] } }), '1/1');
  assert.equal(podReady({}), '0/0');
});

test('container states read as tone and words', () => {
  assert.deepEqual(containerState(undefined), ['pending', 'Pending']);
  assert.deepEqual(containerState({ ready: true, state: { running: {} } }), ['good', 'Running']);
  assert.deepEqual(containerState({ ready: false, state: { running: {} } }), ['warn', 'Running, not ready']);
  assert.deepEqual(containerState({ state: { waiting: { reason: 'CrashLoopBackOff' } } }), ['bad', 'CrashLoopBackOff']);
  assert.deepEqual(containerState({ state: { waiting: { reason: 'ErrImagePull' } } }), ['bad', 'ErrImagePull']);
  assert.deepEqual(containerState({ state: { waiting: { reason: 'ContainerCreating' } } }), ['warn', 'ContainerCreating']);
  assert.deepEqual(containerState({ state: { waiting: {} } }), ['warn', 'Waiting']);
  assert.deepEqual(containerState({ state: { terminated: { exitCode: 0, reason: 'Completed' } } }), ['done', 'Completed (exit 0)']);
  assert.deepEqual(containerState({ state: { terminated: { exitCode: 137 } } }), ['bad', 'Terminated (exit 137)']);
  assert.deepEqual(containerState({ state: {} }), ['pending', 'Unknown']);
});

test('node roles, control planes and conditions', () => {
  const node = labels => ({ metadata: { labels } });
  assert.deepEqual(nodeRoles(node({ 'node-role.kubernetes.io/control-plane': '', 'node-role.kubernetes.io/': '' })), ['control-plane', 'node']);
  assert.deepEqual(nodeRoles(node({ 'kubernetes.io/role': 'master' })), ['master']);
  assert.deepEqual(nodeRoles(node({ 'node-role.kubernetes.io/worker': '', 'kubernetes.io/role': 'worker' })), ['worker']);
  assert.ok(isControlPlane(node({ 'kubernetes.io/role': 'master' })));
  assert.ok(!isControlPlane(node({ 'node-role.kubernetes.io/worker': '' })));
  const conditions = (...c) => ({ status: { conditions: c } });
  assert.deepEqual(nodeCondition({}), ['Unknown', 'warn']);
  assert.deepEqual(nodeCondition(conditions({ type: 'Ready', status: 'True' }, { type: 'DiskPressure', status: 'False' })), ['Ready', 'good']);
  assert.deepEqual(nodeCondition({ ...conditions({ type: 'Ready', status: 'True' }, { type: 'MemoryPressure', status: 'True' }), spec: { unschedulable: true } }), ['Ready, SchedulingDisabled, MemoryPressure', 'warn']);
  assert.deepEqual(nodeCondition(conditions({ type: 'Ready', status: 'Unknown' })), ['NotReady · no heartbeat', 'bad']);
  assert.deepEqual(nodeCondition(conditions({ type: 'Ready', status: 'False' })), ['NotReady', 'bad']);
});

// Conditions that a healthy node has as True: EKS' node monitoring agent and k3s or RKE2 servers add them.
test('a condition that is True on a healthy node is not trouble; a pressure or one of node-problem-detector is', async () => {
  const { nodeTroubles } = await import('./kinds-core.js');
  const { healthTone } = await import('./health.js');
  const { nodeFacts } = await import('./capacity-core.js');
  const { nodeEntries } = await import('./timeline-core.js');
  const at = '2026-12-01T00:00:00Z';
  const node = (...types) => ({ metadata: { name: 'n1', creationTimestamp: at }, status: { conditions: ['Ready', ...types].map(type => ({ type, status: 'True', lastTransitionTime: '2026-12-01T00:20:00Z' })) } });
  for (const types of [['KernelReady', 'ContainerRuntimeReady', 'StorageReady', 'NetworkingReady', 'AcceleratedHardwareReady'], ['EtcdIsVoter']]) {
    const healthy = node(...types);
    assert.deepEqual(nodeTroubles(healthy), []);
    assert.deepEqual(nodeCondition(healthy), ['Ready', 'good']);
    assert.equal(healthTone('nodes', healthy), 'good');
    assert.deepEqual(nodeFacts(healthy).pressures, []);
    assert.deepEqual(nodeEntries([healthy]).map(entry => entry.title), ['Node n1 joined', 'Node n1 became Ready'], 'and the Timeline has nothing to warn about');
  }
  for (const type of ['DiskPressure', 'NetworkUnavailable', 'KernelDeadlock', 'FrequentContainerdRestart']) {
    const troubled = node('KernelReady', type);
    assert.deepEqual(nodeTroubles(troubled), [type]);
    assert.deepEqual(nodeCondition(troubled), [`Ready, ${type}`, 'warn']);
    assert.equal(healthTone('nodes', troubled), 'warn');
    assert.deepEqual(nodeFacts(troubled).pressures, [type]);
    assert.ok(nodeEntries([troubled]).some(entry => entry.title === `${type} on n1` && entry.severity === 'warning'));
  }
});

test('autoscaler metrics pair targets with current values, v2 and v1', () => {
  const v2 = { spec: { metrics: [
    { type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 70 } } },
    { type: 'Pods', pods: { metric: { name: 'requests_per_second' }, target: { type: 'AverageValue', averageValue: '100' } } },
    { type: 'Resource', resource: { name: 'memory', target: { type: 'AverageValue', averageValue: '500Mi' } } },
  ] }, status: { currentMetrics: [
    { type: 'Pods', pods: { metric: { name: 'requests_per_second' }, current: { averageValue: '42' } } },
    { type: 'Resource', resource: { name: 'cpu', current: { averageUtilization: 168 } } },
  ] } };
  assert.deepEqual(hpaMetrics(v2).map(m => [m.name, m.current, m.target]), [['cpu', '168%', '70%'], ['requests_per_second', '42', '100'], ['memory', 'unknown', '500Mi']]);
  const v1 = { spec: { targetCPUUtilizationPercentage: 60 }, status: { currentCPUUtilizationPercentage: 35 } };
  assert.deepEqual(hpaMetrics(v1).map(m => [m.name, m.current, m.target]), [['cpu', '35%', '60%']]);
  assert.deepEqual(hpaMetrics({ spec: {}, status: {} }), []);
  // No current metrics at all (metrics cannot be read): every one is unknown.
  assert.deepEqual(hpaMetrics({ spec: v2.spec, status: {} }).map(m => m.current), ['unknown', 'unknown', 'unknown']);
});

test('a condition that stands for trouble is named in the list, and one that is well is green', () => {
  const marks = (types, ...conditions) => conditionMarks({ status: { conditions: conditions.map(([type, status, reason]) => ({ type, status, reason })) } }, types);
  const hpa = ['AbleToScale', 'ScalingActive', 'ScalingLimited'];
  assert.deepEqual(marks(hpa, ['AbleToScale', 'True'], ['ScalingActive', 'False', 'FailedGetResourceMetric']), [['Not scaling', 'bad'], ['AbleToScale', 'good']]);
  assert.deepEqual(marks(hpa, ['AbleToScale', 'False', 'FailedGetScale']), [['Cannot scale', 'bad']]);
  assert.deepEqual(marks(hpa, ['AbleToScale', 'True'], ['ScalingActive', 'True'], ['ScalingLimited', 'True', 'TooManyReplicas']), [['At its maximum', 'warn'], ['AbleToScale', 'good'], ['ScalingActive', 'good']]);
  // At its minimum with nothing to do, or off because its target is scaled to zero: nothing is wrong.
  assert.deepEqual(marks(hpa, ['ScalingActive', 'True'], ['ScalingLimited', 'True', 'TooFewReplicas']), [['ScalingActive', 'good']]);
  assert.deepEqual(marks(hpa, ['ScalingActive', 'False', 'ScalingDisabled']), [['Scaling off', '']]);
  const vpa = ['RecommendationProvided', 'LowConfidence', 'NoPodsMatched', 'FetchingHistory'];
  assert.deepEqual(marks(vpa, ['RecommendationProvided', 'True'], ['LowConfidence', 'True'], ['FetchingHistory', 'False']), [['Low confidence', 'warn'], ['RecommendationProvided', 'good']]);
  assert.deepEqual(marks(vpa, ['RecommendationProvided', 'False'], ['NoPodsMatched', 'True']), [['No pods matched', 'bad'], ['No recommendation', 'warn']]);
  const gateway = ['Programmed', 'Accepted'];
  assert.deepEqual(marks(gateway, ['Accepted', 'True'], ['Programmed', 'False', 'AddressNotAssigned']), [['Not programmed', 'bad'], ['Accepted', 'good']]);
  assert.deepEqual(marks(gateway, ['Accepted', 'Unknown', 'Pending'], ['Programmed', 'Unknown', 'Pending']), [['Pending', 'warn']], 'no controller has looked at it yet');
  assert.deepEqual(marks(['Accepted'], ['Accepted', 'False', 'InvalidParameters'], ['SupportedVersion', 'True']), [['Not accepted', 'bad']]);
  assert.deepEqual(marks(['Available', 'Progressing', 'ReplicaFailure'], ['Available', 'False'], ['Progressing', 'True'], ['ReplicaFailure', 'True']), [['Not available', 'bad'], ['ReplicaFailure', 'bad'], ['Progressing', 'info']]);
  assert.deepEqual(marks(['Accepted']), []);
});

test("a node's events are those of the kubelet, which gives its name for its uid, and those of the controllers", () => {
  const of = (uid, name, kind = 'Node') => ({ involvedObject: { kind, name, uid } });
  const node = eventsOf({ kind: 'Node', metadata: { name: 'gke-1', uid: 'u-1' } });
  assert.equal(node.fieldSelector, 'involvedObject.kind=Node,involvedObject.name=gke-1');
  assert.ok(node.has(of('gke-1', 'gke-1')), 'SystemOOM from the kubelet');
  assert.ok(node.has(of('u-1', 'gke-1')), 'RegisteredNode from the node controller');
  assert.ok(!node.has(of('u-0', 'gke-1')), 'the node that had this name before');
  const pod = eventsOf({ kind: 'Pod', metadata: { name: 'web', uid: 'u-2' } });
  assert.equal(pod.fieldSelector, 'involvedObject.uid=u-2');
  assert.deepEqual([of('u-2', 'web', 'Pod'), of('web', 'web', 'Pod'), of(undefined, 'web', 'Pod')].map(pod.has), [true, false, true]);
  assert.equal(eventsOf({ kind: 'Pod', metadata: { name: 'web' } }).fieldSelector, undefined);
});
