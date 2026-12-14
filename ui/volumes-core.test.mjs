import test from 'node:test';
import assert from 'node:assert/strict';
import { indexVolumes, volumeFill, usedText, volumeProblem } from './volumes-core.js';

const GB = 1e9;
const u = (used, capacity, inodesUsed = 0, inodes = 0) => ({ namespace: 'db', name: 'data', usedBytes: used, capacityBytes: capacity, availableBytes: capacity - used, inodesUsed, inodes, inodesFree: inodes - inodesUsed });

test('fill levels: 85 % warns, 95 % is critical, for bytes or inodes, whichever is fuller', () => {
  assert.equal(volumeFill(u(84 * GB, 100 * GB)).level, '');
  assert.equal(volumeFill(u(85 * GB, 100 * GB)).level, 'warning');
  assert.equal(volumeFill(u(95 * GB, 100 * GB)).level, 'critical');
  const inodes = volumeFill(u(10 * GB, 100 * GB, 960, 1000));
  assert.equal(inodes.level, 'critical'); assert.ok(inodes.byInodes);
  assert.equal(volumeFill(u(0, 0)).level, '');
  assert.equal(volumeFill(null), null);
});

test('used text and the Problems wording', () => {
  assert.equal(usedText(u(41 * GB, 50 * GB)), '38.2 GiB of 46.6 GiB');
  const warn = volumeProblem(u(90 * GB, 100 * GB));
  assert.equal(warn.severity, 'warning'); assert.equal(warn.title, 'Volume filling up');
  assert.match(warn.detail, /^90% full: .* left$/);
  const inodes = volumeProblem(u(1 * GB, 100 * GB, 9990, 10000));
  assert.equal(inodes.severity, 'critical');
  assert.match(inodes.detail, /99% of its inodes are used \(10 left\)/);
  assert.equal(volumeProblem(u(1 * GB, 100 * GB)), null);
});

test('the answer is indexed by namespace and name', () => {
  const map = indexVolumes({ items: [u(1, 2)] });
  assert.equal(map.get('db/data').usedBytes, 1);
});

import { canExpand, nextClaimSize, sizeProblem, expandManifest, resizeStatus, claimSize } from './volumes-core.js';

test('expansion: allowed only for a bound claim whose StorageClass allows it', () => {
  const pvc = { spec: { storageClassName: 'standard-rwo', resources: { requests: { storage: '50Gi' } } }, status: { phase: 'Bound', capacity: { storage: '50Gi' } } };
  assert.equal(canExpand(pvc, { metadata: { name: 'standard-rwo' }, allowVolumeExpansion: true }).allowed, true);
  assert.match(canExpand(pvc, { metadata: { name: 'standard-rwo' } }).why, /does not allow expansion/);
  assert.match(canExpand(pvc, null).why, /could not be read/);
  assert.equal(canExpand({ ...pvc, status: { phase: 'Pending' } }, { allowVolumeExpansion: true }).allowed, false);
  assert.equal(claimSize(pvc), '50Gi');
});

test('the next size steps up and the typed size must be larger', () => {
  assert.equal(nextClaimSize('50Gi'), '75Gi');
  assert.equal(nextClaimSize('1Gi'), '2Gi');
  assert.equal(nextClaimSize('500Mi'), '2Gi');
  assert.equal(nextClaimSize('200Gi'), '300Gi');
  assert.equal(nextClaimSize('130Gi'), '200Gi');
  assert.equal(sizeProblem('75Gi', '50Gi'), '');
  assert.match(sizeProblem('40Gi', '50Gi'), /cannot shrink/);
  assert.match(sizeProblem('50Gi', '50Gi'), /larger/);
  assert.match(sizeProblem('lots', '50Gi'), /Enter a size/);
});

test('the manifest keeps what was last applied and changes only the size', () => {
  const lastApplied = JSON.stringify({ apiVersion: 'v1', kind: 'PersistentVolumeClaim', metadata: { name: 'data', namespace: 'db' }, spec: { accessModes: ['ReadWriteOnce'], storageClassName: 'standard-rwo', resources: { requests: { storage: '50Gi' } } } });
  const pvc = { metadata: { name: 'data', namespace: 'db', annotations: { 'kubectl.kubernetes.io/last-applied-configuration': lastApplied } }, spec: {} };
  assert.deepEqual(expandManifest(pvc, '75Gi'), { apiVersion: 'v1', kind: 'PersistentVolumeClaim', metadata: { name: 'data', namespace: 'db' }, spec: { accessModes: ['ReadWriteOnce'], storageClassName: 'standard-rwo', resources: { requests: { storage: '75Gi' } } } });
  assert.deepEqual(expandManifest({ metadata: { name: 'x', namespace: 'y' } }, '2Gi'), { apiVersion: 'v1', kind: 'PersistentVolumeClaim', metadata: { name: 'x', namespace: 'y' }, spec: { resources: { requests: { storage: '2Gi' } } } });
});

test('resize status from the claim\'s conditions', () => {
  assert.match(resizeStatus({ status: { conditions: [{ type: 'FileSystemResizePending', status: 'True' }] } }), /grows when a pod that uses it starts again/);
  assert.match(resizeStatus({ status: { conditions: [{ type: 'Resizing', status: 'True' }] } }), /growing the volume/);
  assert.match(resizeStatus({ spec: { resources: { requests: { storage: '75Gi' } } }, status: { capacity: { storage: '50Gi' } } }), /Asked for 75Gi, has 50Gi/);
  assert.equal(resizeStatus({ spec: { resources: { requests: { storage: '50Gi' } } }, status: { capacity: { storage: '50Gi' } } }), '');
});
