import test from 'node:test';
import assert from 'node:assert/strict';
import { activeCount, createForwardsPoller, forwardsMovedText, serverChangedText, statusText, statusLevel } from './forwards.js';

test('only running forwards are counted', () => {
  assert.equal(activeCount([{ status: 'ready' }, { status: 'starting' }, { status: 'error' }, { status: 'stopped' }]), 2);
  assert.equal(activeCount([]), 0);
});

test('the poller reports changes and polls only while forwards exist', async () => {
  const timers = []; const counts = []; let items = [{ status: 'ready' }];
  const poller = createForwardsPoller({ fetchItems: async () => items, onCount: n => counts.push(n), setTimer: fn => { timers.push(fn); return timers.length; }, clearTimer: () => {} });
  await poller.refresh();
  assert.deepEqual(counts, [1]); assert.equal(timers.length, 1);
  await timers[0]();
  assert.deepEqual(counts, [1], 'an unchanged count is not reported again');
  assert.equal(timers.length, 2);
  items = [{ status: 'error' }];
  await timers[1]();
  assert.deepEqual(counts, [1, 0]); assert.equal(timers.length, 3, 'a failing forward is still polled');
  items = [];
  await timers[2]();
  assert.equal(timers.length, 3, 'no forwards, no polling');
  assert.equal(poller.count, 0);
});

test('while somebody looks at a forward it is polled every two seconds, answered or not', async () => {
  const waits = []; const seen = []; let watched = true; let items = [];
  const poller = createForwardsPoller({ fetchItems: async () => { if (!items) throw new Error('down'); return items; }, onCount: () => {}, onItems: (list, askedAt) => seen.push([list.length, askedAt]), watched: () => watched, setTimer: (fn, ms) => { waits.push(ms); return 1; }, clearTimer: () => {}, now: () => 7 });
  await poller.refresh();
  items = null;
  await poller.refresh();
  assert.deepEqual([waits, seen], [[2000, 2000], [[0, 7]]]);
  watched = false; items = [{ status: 'ready' }];
  await poller.refresh();
  assert.deepEqual(waits, [2000, 2000, 15000]);
});

test('a failed poll keeps the last count and does not throw', async () => {
  const counts = [];
  const poller = createForwardsPoller({ fetchItems: async () => { throw new Error('down'); }, onCount: n => counts.push(n), setTimer: () => 1, clearTimer: () => {} });
  await poller.refresh();
  assert.deepEqual(counts, []);
});

test('status text', () => {
  assert.equal(statusText({ status: 'ready' }), 'ready');
  assert.equal(statusText({ status: 'ready', restarts: 2 }), 'ready · restarted 2×');
  assert.equal(statusText({ status: 'error', lastError: 'lost connection to pod' }), 'error: lost connection to pod');
  assert.equal(statusText({ status: 'error' }), 'error: the forward stopped');
  assert.equal(statusText({ status: 'starting', restarts: 1 }), 'starting · restarted 1×');
  assert.equal(statusLevel({ status: 'error' }), 'bad');
});

test('a session left on the previous cluster says which name moved and what to do', () => {
  const text = serverChangedText('prod', 'Restart it to reach the new one.');
  assert.equal(text, '“prod” now points at another cluster in your kubeconfig. This is still connected to the cluster it pointed at before. Restart it to reach the new one.');
  assert.match(serverChangedText('prod, prod-eu', 'Restart them.'), /^“prod”, “prod-eu” now point at another cluster in your kubeconfig\. This is still connected to the cluster they pointed at before\./);
});

test('the Port forwarding note names the forwards, for one moved name or several', () => {
  assert.equal(forwardsMovedText(['swap']), '“swap” now points at another cluster in your kubeconfig. Forwards marked “Still on the previous cluster” still reach the cluster it pointed at before; restart them to reach the new one.');
  assert.match(forwardsMovedText(['a', 'b']), /^“a”, “b” now point at other clusters in your kubeconfig\. .* still reach the clusters they pointed at before; restart them to reach the new ones\.$/);
});
