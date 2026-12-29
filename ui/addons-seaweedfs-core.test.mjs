import test from 'node:test';
import assert from 'node:assert/strict';
import { healthTiles, fillTone, componentTitle, readyTone } from './addons-seaweedfs-core.js';

const server = (extra = {}) => ({ pod: 'seaweedfs-volume-0', volumes: 12, maxVolumes: 395, readOnly: 0, diskBytes: 20957446144, diskUsedBytes: 19030016, diskErrors: 0, quarantined: 0, ...extra });
const health = (extra = {}) => ({ leader: 'seaweedfs-master-0', growthFrozen: false, underReplicated: 0, writable: 12, crowded: 0, volumeServers: [server(), server()], notes: [], ...extra });
const tile = (title, extra) => healthTiles(health(extra)).find(item => item.title === title);

test('a healthy installation: six tiles, none of them amber or red', () => {
  const tiles = healthTiles(health());
  assert.deepEqual(tiles.map(item => [item.title, item.value]), [['Leader', 'seaweedfs-master-0'], ['Volumes', '24 of 790 slots'], ['Under-replicated', '0'], ['Read-only volumes', '0'], ['Disk used', '<1%'], ['Disk errors', '0']]);
  assert.ok(tiles.every(item => item.tone === 'good'));
  assert.equal(tiles[1].detail, 'on 2 volume servers · 12 writable');
});

test('what is wrong is red, what is close to it amber', () => {
  assert.deepEqual([tile('Leader', { leader: '' }).value, tile('Leader', { leader: '' }).tone], ['None', 'bad']);
  assert.equal(tile('Under-replicated', { underReplicated: 1 }).tone, 'bad');
  assert.deepEqual([tile('Growth', { growthFrozen: true }).value, tile('Growth', { growthFrozen: true }).tone, tile('Growth')], ['Frozen', 'bad', undefined]);
  assert.equal(tile('Read-only volumes', { volumeServers: [server({ readOnly: 2 })] }).tone, 'warn');
  assert.equal(tile('Disk errors', { volumeServers: [server({ diskErrors: 1 })] }).tone, 'bad');
  assert.equal(tile('Disk errors', { volumeServers: [server({ quarantined: 1 })] }).tone, 'warn');
  assert.equal(tile('Volumes', { volumeServers: [server({ volumes: 85, maxVolumes: 100 })] }).tone, 'warn');
  assert.deepEqual([84, 85, 94, 95].map(used => fillTone(used, 100)), ['good', 'warn', 'warn', 'bad']);
});

test('what is not known is a dash without a colour, never a zero', () => {
  for (const title of ['Leader', 'Under-replicated']) assert.deepEqual([tile(title, { leader: null, underReplicated: null, writable: null }).value, tile(title, { leader: null, underReplicated: null, writable: null }).tone], ['—', '']);
  for (const title of ['Volumes', 'Read-only volumes', 'Disk used', 'Disk errors']) assert.equal(tile(title, { volumeServers: [] }).value, '—', title);
  assert.doesNotMatch(tile('Volumes', { writable: null }).detail, /writable/);
  assert.deepEqual(healthTiles(null), []);
});

test('a volume server without a limit shows its volumes alone', () => {
  assert.equal(tile('Volumes', { volumeServers: [server({ maxVolumes: 0 })] }).value, '12');
});

test('components by name, a group of volume servers with its own', () => {
  assert.equal(componentTitle('volume-fast'), 'Volume servers · fast');
  assert.equal(componentTitle('s3'), 'S3');
  assert.equal(componentTitle('seaweedfs-all-in-one'), 'seaweedfs-all-in-one');
  assert.deepEqual([[1, 1], [1, 2], [0, 1], [0, 0]].map(([ready, desired]) => readyTone({ ready, desired })), ['good', 'warn', 'bad', 'good']);
});
