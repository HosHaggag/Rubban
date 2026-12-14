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
