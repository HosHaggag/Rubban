import test from 'node:test';
import assert from 'node:assert/strict';
import { createRetry } from './retry.js';

// A retry with a timer that runs when the test says so.
function harness() {
  const timers = new Map(); let seq = 0; const asked = [];
  const retry = createRetry({ every: 30_000, setTimer: (fn, ms) => { timers.set(++seq, { fn, ms }); return seq; }, clearTimer: id => timers.delete(id) });
  const ask = part => () => asked.push(part);
  return { retry, asked, timers, fail: (part, error = { status: 502 }) => retry.failed(part, ask(part), error), elapse: () => { const due = [...timers.values()]; timers.clear(); due.forEach(({ fn }) => fn()); } };
}

test('what failed is asked again after half a minute, once per failure', () => {
  const { asked, timers, fail, elapse } = harness();
  fail('namespaces'); fail('kinds');
  assert.deepEqual([...timers.values()].map(timer => timer.ms), [30_000], 'one timer for all of it');
  elapse();
  assert.deepEqual(asked, ['namespaces', 'kinds']);
  elapse();
  assert.equal(asked.length, 2, 'an answer ends it');
  fail('namespaces'); elapse();
  assert.deepEqual(asked, ['namespaces', 'kinds', 'namespaces'], 'another failure is asked again too');
});

test('asked for now, it does not wait for the timer and is not asked twice', () => {
  const { retry, asked, timers, fail, elapse } = harness();
  retry.now();
  assert.deepEqual(asked, [], 'nothing to ask while everything was answered');
  fail('namespaces'); retry.now();
  assert.deepEqual(asked, ['namespaces']);
  assert.equal(timers.size, 0); elapse();
  assert.equal(asked.length, 1);
});

test('an expired sign-in is asked again only when the user asks', () => {
  const { retry, asked, timers, fail } = harness();
  fail('namespaces', { status: 502, code: 'credentials' });
  assert.equal(timers.size, 0, 'a sign-in helper could open the browser every time');
  retry.now();
  assert.deepEqual(asked, ['namespaces']);
});

test('what the cluster refuses is not asked again', () => {
  const { retry, asked, timers, fail } = harness();
  fail('namespaces', { status: 403 });
  assert.equal(timers.size, 0);
  retry.now();
  assert.deepEqual(asked, []);
});

test('nothing is asked of a cluster that is no longer in front', () => {
  const { retry, asked, timers, fail } = harness();
  fail('namespaces'); retry.stop();
  assert.equal(timers.size, 0);
  fail('kinds'); retry.now();
  assert.deepEqual(asked, []);
});
