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
