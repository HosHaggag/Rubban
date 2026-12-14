import test from 'node:test';
import assert from 'node:assert/strict';
import { createVolumeUsage } from './volumes.js';

function fakeTimers() {
  const timers = { intervals: new Map(), next: 1 };
  timers.setInterval = fn => { const id = timers.next++; timers.intervals.set(id, fn); return id; };
  timers.clearInterval = id => timers.intervals.delete(id);
  return timers;
}
const tick = () => new Promise(resolve => setTimeout(resolve, 0));

test('reads only while a view watches, once a minute, and stops when the last one closes', async () => {
  const calls = [];
  const timers = fakeTimers();
  const store = createVolumeUsage({ timers, api: async (path, { query }) => { calls.push(query.context); return { permitted: true, items: [{ namespace: 'db', name: 'data', usedBytes: 9, capacityBytes: 10 }] }; } });
  assert.equal(calls.length, 0);
  const a = new AbortController(); const b = new AbortController();
  store.watch('dev', a.signal); store.watch('dev', b.signal);
  await tick();
  assert.deepEqual(calls, ['dev']);
  assert.equal(store.get('db', 'data').usedBytes, 9);
  assert.equal(timers.intervals.size, 1);
  a.abort();
  assert.equal(timers.intervals.size, 1, 'another view still watches');
  b.abort();
  assert.equal(timers.intervals.size, 0);
});

test('a refused cluster is remembered as not permitted, and another context starts empty', async () => {
  const timers = fakeTimers();
  const store = createVolumeUsage({ timers, api: async (path, { query }) => (query.context === 'prod' ? { permitted: false, items: [], message: 'Your identity may not read the kubelet summary (get nodes/proxy), so volume usage cannot be shown.' } : { permitted: true, items: [{ namespace: 'db', name: 'data', usedBytes: 1, capacityBytes: 2 }] }) });
  const s = new AbortController();
  store.watch('dev', s.signal); await tick();
  assert.ok(store.get('db', 'data'));
  store.watch('prod', s.signal);
  assert.equal(store.get('db', 'data'), null);
  await tick();
  assert.equal(store.permitted, false);
  assert.match(store.message, /nodes\/proxy/);
});
