import test from 'node:test';
import assert from 'node:assert/strict';
import { completeRelease } from './helm-release.js';

const history = [
  { revision: 1, updated: '2026-12-14T20:00:00Z', status: 'superseded', chart: 'payments-api-2.3.0', app_version: '4.2.0', description: 'Install complete' },
  { revision: 2, updated: '2026-12-14T22:00:00Z', status: 'failed', chart: 'payments-api-2.4.0', app_version: '4.3.0', description: 'Upgrade failed' },
];

test('a release opened by name gets its chart, status, revision and time from the newest revision (T-024)', () => {
  const release = completeRelease({ name: 'payments-api', namespace: 'platform' }, history);
  assert.deepEqual(release, { name: 'payments-api', namespace: 'platform', revision: 2, chart: 'payments-api-2.4.0', status: 'failed', updated: '2026-12-14T22:00:00Z', app_version: '4.3.0' });
  assert.equal(completeRelease({ name: 'x', namespace: 'y' }, [...history].reverse()).revision, 2, 'order of the history does not matter');
});

test('a release from the list keeps its own fields', () => {
  const row = { name: 'payments-api', namespace: 'platform', revision: '2', chart: 'payments-api-2.4.0', status: 'failed', updated: '2026-12-14 22:00:00 +0000 UTC', app_version: '4.3.0' };
  assert.deepEqual(completeRelease(row, history), row);
  assert.deepEqual(completeRelease({ name: 'a', namespace: 'b' }, []), { name: 'a', namespace: 'b' }, 'no history: unchanged');
});
