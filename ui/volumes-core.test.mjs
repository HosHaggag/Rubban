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
