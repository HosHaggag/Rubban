import test from 'node:test';
import assert from 'node:assert/strict';
import { diagnoseNode, blastRadius, workloadOf } from './diagnose-objects.js';

const NOW = Date.parse('2026-12-14T23:30:00Z');
const ago = m => new Date(NOW - m * 60000).toISOString();
const node = (conditions, spec = {}) => ({ metadata: { name: 'node-3' }, spec, status: { conditions } });
const pod = (name, nodeName, owner, ready = true, hash = '5d8f7c9b8') => ({ metadata: { name, namespace: 'shop', labels: { 'pod-template-hash': hash }, ownerReferences: [{ ...owner, controller: true }] }, spec: { nodeName }, status: { phase: 'Running', conditions: [{ type: 'Ready', status: ready ? 'True' : 'False' }] } });

test('nodes: unreachable, not ready with a CNI message, pressure, cordoned', () => {
  const [gone] = diagnoseNode(node([{ type: 'Ready', status: 'Unknown', reason: 'NodeStatusUnknown', message: 'Kubelet stopped posting node status.', lastTransitionTime: ago(12) }]), { now: NOW });
  assert.equal(gone.code, 'node-unreachable'); assert.equal(gone.text, 'Kubelet stopped posting node status. (12 min ago)');
  // No pods on it: the default 300 s, which ran out 7 minutes ago.
  assert.match(gone.hints[0], /Its pods tolerate an unreachable node for 300 s, which ran out 7 min ago, so they should have been evicted by now\. A node that cannot report cannot confirm the deletion/);
  const [cni] = diagnoseNode(node([{ type: 'Ready', status: 'False', reason: 'KubeletNotReady', message: 'container runtime network not ready: NetworkReady=false reason:NetworkPluginNotReady message:Network plugin returns error: cni plugin not initialized' }]), { now: NOW });
  assert.match(cni.hints[0], /container network \(CNI\)/);
  const disk = diagnoseNode(node([{ type: 'Ready', status: 'True' }, { type: 'DiskPressure', status: 'True', reason: 'KubeletHasDiskPressure', message: 'kubelet has disk pressure' }], { unschedulable: true }), { now: NOW });
  assert.deepEqual(disk.map(f => f.code), ['node-DiskPressure', 'node-cordoned']);
  assert.deepEqual(diagnoseNode(node([{ type: 'Ready', status: 'True' }]), { now: NOW }), []);
});

test('blast radius: the workloads whose ready pods all run on that node', () => {
  const web = { kind: 'ReplicaSet', name: 'web-5d8f7c9b8' }; const api = { kind: 'ReplicaSet', name: 'api-7c66c444db' }; const db = { kind: 'StatefulSet', name: 'db' }; const agent = { kind: 'DaemonSet', name: 'agent' };
  const pods = [pod('web-1', 'node-3', web), pod('web-2', 'node-3', web), pod('api-1', 'node-3', api, true, '7c66c444db'), pod('api-2', 'node-1', api, true, '7c66c444db'), pod('db-0', 'node-3', db, true, undefined), pod('agent-x', 'node-3', agent, true, undefined), pod('web-3', 'node-1', web, false)];
  assert.deepEqual(workloadOf(pods[0]), { kind: 'Deployment', name: 'web', namespace: 'shop' });
  assert.deepEqual(blastRadius('node-3', pods).map(w => `${w.kind}/${w.name}:${w.ready}`), ['StatefulSet/db:1', 'Deployment/web:2']);
  const findings = diagnoseNode(node([{ type: 'Ready', status: 'Unknown', message: 'Kubelet stopped posting node status.' }]), { pods, now: NOW });
  const blast = findings.find(f => f.code === 'node-blast');
  assert.equal(blast.title, '2 workloads have every ready pod here');
  assert.equal(blast.text, 'StatefulSet shop/db (1 ready), Deployment shop/web (2 ready).');
});

import { diagnoseService, diagnoseIngress } from './diagnose-objects.js';

const svcPod = (name, labels, ready = true, ports = [{ name: 'http', containerPort: 8080 }]) => ({ metadata: { name, namespace: 'shop', labels }, spec: { containers: [{ name: 'app', ports }] }, status: { phase: 'Running', conditions: [{ type: 'Ready', status: ready ? 'True' : 'False' }] } });
const service = (selector, ports = [{ name: 'http', port: 80, targetPort: 'http' }]) => ({ metadata: { name: 'web', namespace: 'shop' }, spec: { type: 'ClusterIP', selector, ports } });

test('services: a selector that matches nothing names the closest labels', () => {
  const pods = [svcPod('web-1', { app: 'web', tier: 'frontend' }), svcPod('web-2', { app: 'web', tier: 'frontend' }), svcPod('db-0', { app: 'db' })];
  const [f] = diagnoseService(service({ app: 'web', tier: 'front' }), { pods });
  assert.equal(f.code, 'svc-no-match');
  assert.match(f.text, /^Selector app=web, tier=front: no pod in shop/);
  assert.equal(f.hints[0], 'Closest in this namespace: 2 pods with tier=frontend. Fix the selector or the pods\' labels.');
  assert.match(diagnoseService(service({ app: 'nothing' }), { pods })[0].hints[0], /No pod in this namespace carries/);
});

test('services: matching pods that are not ready, and a named targetPort nobody declares', () => {
  const notReady = diagnoseService(service({ app: 'web' }), { pods: [svcPod('web-1', { app: 'web' }, false)] });
  assert.equal(notReady[0].code, 'svc-not-ready'); assert.equal(notReady[0].open.item.metadata.name, 'web-1');
  const port = diagnoseService(service({ app: 'web' }, [{ name: 'metrics', port: 9090, targetPort: 'metrics' }]), { pods: [svcPod('web-1', { app: 'web' })] });
  assert.deepEqual(port.map(f => f.code), ['svc-port-name']);
  assert.deepEqual(diagnoseService(service({ app: 'web' }), { pods: [svcPod('web-1', { app: 'web' })] }), []);
  assert.deepEqual(diagnoseService({ metadata: { name: 'x', namespace: 'shop' }, spec: { type: 'ExternalName', externalName: 'db.example.com' } }), []);
});

test('ingresses: missing Service, missing port, missing or expiring TLS Secret', () => {
  const ing = { metadata: { name: 'shop', namespace: 'shop' }, spec: { tls: [{ hosts: ['shop.example.com'], secretName: 'shop-tls' }, { hosts: ['old.example.com'], secretName: 'gone-tls' }], rules: [{ host: 'shop.example.com', http: { paths: [{ path: '/', backend: { service: { name: 'web', port: { number: 8080 } } } }, { path: '/api', backend: { service: { name: 'api', port: { number: 80 } } } }] } }] } };
  const services = [service({ app: 'web' })];
  const secrets = [{ metadata: { name: 'shop-tls', namespace: 'shop' }, type: 'kubernetes.io/tls', tlsCertificate: { notAfter: new Date(NOW + 2 * 86_400_000).toISOString() } }];
  const findings = diagnoseIngress(ing, { services, secrets, now: NOW });
  assert.deepEqual(findings.map(f => f.code), ['ing-no-port', 'ing-no-service', 'ing-cert', 'ing-no-secret']);
  assert.match(findings[0].text, /port 8080 of Service `web`, which has 80 \(http\)/);
  assert.equal(findings[2].tone, 'bad'); assert.match(findings[2].text, /expires in 2 days/);
});

import { diagnosePendingClaim, waitsForFirstConsumer } from './diagnose-objects.js';

const claim = (spec = {}, extra = {}) => ({ metadata: { name: 'data', namespace: 'shop', creationTimestamp: ago(20), ...extra }, spec: { accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '10Gi' } }, ...spec }, status: { phase: 'Pending' } });
const sc = (name, extra = {}) => ({ metadata: { name, ...(extra.default ? { annotations: { 'storageclass.kubernetes.io/is-default-class': 'true' } } : {}) }, provisioner: 'ebs.csi.aws.com', volumeBindingMode: extra.mode || 'Immediate' });

test('claims: no default class, a class that does not exist, an empty class', () => {
  assert.equal(diagnosePendingClaim(claim(), { storageClasses: [sc('gp3')], now: NOW })[0].code, 'pvc-no-default');
  const missing = diagnosePendingClaim(claim({ storageClassName: 'fast' }), { storageClasses: [sc('gp3', { default: true })], now: NOW })[0];
  assert.equal(missing.code, 'pvc-no-class'); assert.match(missing.text, /`fast`.*\(it has `gp3`\)/);
  assert.equal(diagnosePendingClaim(claim({ storageClassName: '' }), { now: NOW })[0].code, 'pvc-static');
});

test('claims: WaitForFirstConsumer without a pod is normal; failed or slow provisioning is not', () => {
  const classes = [sc('gp3', { default: true, mode: 'WaitForFirstConsumer' })];
  const [wait] = diagnosePendingClaim(claim(), { storageClasses: classes, now: NOW });
  assert.equal(wait.code, 'pvc-first-consumer'); assert.match(wait.title, /normal/);
  assert.ok(waitsForFirstConsumer(claim(), classes, []));
  const user = { metadata: { name: 'db-0', namespace: 'shop' }, spec: { volumes: [{ persistentVolumeClaim: { claimName: 'data' } }] }, status: { phase: 'Pending' } };
  assert.ok(!waitsForFirstConsumer(claim(), classes, [user]));
  const events = [{ reason: 'ProvisioningFailed', type: 'Warning', message: 'failed to provision volume with StorageClass "gp3": rpc error: code = ResourceExhausted desc = Could not create volume: VolumeLimitExceeded: maximum number of volumes reached', lastTimestamp: ago(1) }];
  const [failed] = diagnosePendingClaim(claim({ storageClassName: 'gp3' }), { storageClasses: [sc('gp3')], events, now: NOW });
  assert.equal(failed.code, 'pvc-provisioning-failed'); assert.match(failed.text, /VolumeLimitExceeded/);
  const slow = diagnosePendingClaim(claim({ storageClassName: 'gp3' }), { storageClasses: [sc('gp3')], events: [{ reason: 'ExternalProvisioning', type: 'Normal', message: 'Waiting for a volume to be created either by the external provisioner \'ebs.csi.aws.com\' or manually by the system administrator. If volume creation is delayed, please verify that the provisioner is running and correctly registered.', lastTimestamp: ago(1) }, { reason: 'ExternalProvisioning', type: 'Normal', message: 'waiting for a volume to be created, either by external provisioner "ebs.csi.aws.com" or manually created by system administrator', lastTimestamp: ago(2) }], now: NOW })[0];
  assert.equal(slow.code, 'pvc-provisioner'); assert.equal(slow.tone, 'bad'); assert.match(slow.title, /ebs\.csi\.aws\.com/);
});

import { diagnoseHPA } from './diagnose-objects.js';

const hpa = conditions => ({ metadata: { name: 'web', namespace: 'shop' }, spec: { scaleTargetRef: { kind: 'Deployment', name: 'web' }, minReplicas: 2, maxReplicas: 10 }, status: { conditions } });

test('autoscalers: missing target, missing request, no metrics API, pinned at max', () => {
  const [target] = diagnoseHPA(hpa([{ type: 'AbleToScale', status: 'False', reason: 'FailedGetScale', message: 'the HPA controller was unable to get the target\'s current scale: deployments/scale.apps "web" not found' }]));
  assert.equal(target.code, 'hpa-no-target'); assert.match(target.hints[0], /Deployment `web` is not in this namespace/);
  const [request] = diagnoseHPA(hpa([{ type: 'AbleToScale', status: 'True' }, { type: 'ScalingActive', status: 'False', reason: 'FailedGetResourceMetric', message: 'the HPA was unable to compute the replica count: failed to get cpu utilization: missing request for cpu in container app of Pod web-5d8f7c9b8-x7k2p' }]));
  assert.equal(request.code, 'hpa-no-metrics'); assert.equal(request.hints[0], 'Set a cpu request on container `app`: utilization is measured as a share of the request.');
  const [api] = diagnoseHPA(hpa([{ type: 'ScalingActive', status: 'False', reason: 'FailedGetResourceMetric', message: 'the HPA was unable to compute the replica count: failed to get memory utilization: unable to get metrics for resource memory: unable to fetch metrics from resource metrics API: the server could not find the requested resource (get pods.metrics.k8s.io)' }]));
  assert.match(api.hints[0], /metrics-server\) is not installed/);
  const max = diagnoseHPA(hpa([{ type: 'AbleToScale', status: 'True' }, { type: 'ScalingActive', status: 'True' }, { type: 'ScalingLimited', status: 'True', reason: 'TooManyReplicas', message: 'the desired replica count is more than the maximum replica count' }]));
  assert.deepEqual(max.map(f => f.code), ['hpa-at-max']); assert.equal(max[0].title, 'Pinned at its maximum (10 replicas)');
  assert.deepEqual(diagnoseHPA(hpa([{ type: 'ScalingLimited', status: 'True', reason: 'TooFewReplicas', message: 'the desired replica count is less than the minimum replica count' }])), [], 'resting at the minimum is normal');
  assert.deepEqual(diagnoseHPA(hpa([{ type: 'AbleToScale', status: 'True', reason: 'SucceededGetScale' }, { type: 'ScalingActive', status: 'False', reason: 'ScalingDisabled', message: 'scaling is disabled since the replica count of the target is zero' }, { type: 'ScalingLimited', status: 'True', reason: 'TooManyReplicas', message: 'the desired replica count is more than the maximum replica count' }])), [], 'switched off while its target is scaled to zero');
  const fromEvent = diagnoseHPA({ ...hpa(undefined), status: {} }, { events: [{ reason: 'FailedGetResourceMetric', type: 'Warning', message: 'failed to get cpu utilization: unable to get metrics for resource cpu: no metrics returned from resource metrics API', lastTimestamp: ago(1) }] });
  assert.match(fromEvent[0].hints[0], /no samples for its pods yet/);
});

test('claims: a missing StorageClass leads, even though the controller reports it as ProvisioningFailed', () => {
  const events = [{ reason: 'ProvisioningFailed', type: 'Warning', message: 'storageclass.storage.k8s.io "fast-ssd" not found', lastTimestamp: ago(1) }];
  const findings = diagnosePendingClaim(claim({ storageClassName: 'fast-ssd' }), { storageClasses: [sc('standard-rwo', { default: true })], events, now: NOW });
  assert.deepEqual(findings.map(f => f.code), ['pvc-no-class']);
  assert.match(findings[0].text, /`fast-ssd`.*\(it has `standard-rwo`\)/);
});

test('a ReplicaSet pod belongs to its Deployment even without the pod-template-hash label', () => {
  const p = { metadata: { name: 'app-0-7c66c444db-x2k9p', namespace: 'ns-00', ownerReferences: [{ kind: 'ReplicaSet', name: 'app-0-7c66c444db', controller: true }] } };
  assert.deepEqual(workloadOf(p), { kind: 'Deployment', name: 'app-0', namespace: 'ns-00' });
  const bare = { metadata: { name: 'x', namespace: 'ns-00', ownerReferences: [{ kind: 'ReplicaSet', name: 'standalone', controller: true }] } };
  assert.deepEqual(workloadOf(bare), { kind: 'ReplicaSet', name: 'standalone', namespace: 'ns-00' }, 'a ReplicaSet name without a hash stays a ReplicaSet');
});

test('a pod-template-hash label that does not match its ReplicaSet does not hide the Deployment (U-002)', () => {
  const p = { metadata: { name: 'app-0-7c66c444db-x2k9p', namespace: 'ns-00', labels: { 'pod-template-hash': '5f3a1' }, ownerReferences: [{ kind: 'ReplicaSet', name: 'app-0-7c66c444db', controller: true }] } };
  assert.deepEqual(workloadOf(p), { kind: 'Deployment', name: 'app-0', namespace: 'ns-00' });
});

test('claimsInUse indexes the same claims claimInUse finds', async () => {
  const { claimsInUse, claimInUse } = await import('./diagnose-objects.js');
  const pod = (ns, claim, phase = 'Running') => ({ metadata: { namespace: ns }, status: { phase }, spec: { volumes: [{ name: 'v', persistentVolumeClaim: { claimName: claim } }, { name: 'c', configMap: { name: 'x' } }] } });
  const pods = [pod('a', 'one'), pod('b', 'two'), pod('a', 'done', 'Succeeded'), pod('a', 'gone', 'Failed')];
  const set = claimsInUse(pods);
  for (const [ns, name] of [['a', 'one'], ['b', 'two'], ['a', 'two'], ['a', 'done'], ['a', 'gone']]) {
    assert.equal(set.has(`${ns}/${name}`), claimInUse({ metadata: { namespace: ns, name } }, pods), `${ns}/${name}`);
  }
});

test('nodes: an unreachable node says when its pods are evicted, from their own tolerations', () => {
  const down = node([{ type: 'Ready', status: 'Unknown', message: 'Kubelet stopped posting node status.', lastTransitionTime: ago(2) }]);
  const on = (name, seconds) => ({ metadata: { name, namespace: 'shop' }, spec: { nodeName: 'node-3', tolerations: [{ key: 'node.kubernetes.io/unreachable', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: seconds }] }, status: { phase: 'Running' } });
  const elsewhere = { ...on('far', 30), spec: { ...on('far', 30).spec, nodeName: 'node-9' } };
  assert.match(diagnoseNode(down, { pods: [on('a', 300), on('b', 300), elsewhere], now: NOW })[0].hints[0], /Its pods tolerate an unreachable node for 300 s: they are evicted in about 3 min, and their controllers create replacements on other nodes\.$/);
  assert.match(diagnoseNode(down, { pods: [on('a', 60), on('b', 600)], now: NOW })[0].hints[0], /the first were due to be evicted 60 s ago, the last are due in about 8 min\.$/);
});
