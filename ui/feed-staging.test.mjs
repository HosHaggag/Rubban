import test from 'node:test';
import assert from 'node:assert/strict';
import { createStaging, stage, partialList, loadingText, letGo, NOTHING_YET } from './feed-staging.js';

const key = item => item.metadata.uid;
const pod = n => ({ metadata: { uid: `u${n}`, name: `pod-${n}`, namespace: 'shop' } });

test('the staged first list: pages accumulate, the estimate comes from remaining, a reset starts over', () => {
  const staging = createStaging();
  assert.equal(partialList(staging, false), null, 'nothing before reset');
  assert.equal(stage(staging, { type: 'items', items: [pod(1)] }, key), false, 'items without a reset are ignored');
  stage(staging, { type: 'reset' }, key);
  assert.equal(partialList(staging, false), null, 'nothing to draw yet');
  stage(staging, { type: 'items', items: [pod(1), pod(2)] }, key);
  stage(staging, { type: 'items', items: [pod(3)], remaining: 9997 }, key);
  assert.deepEqual({ ...partialList(staging, false), items: undefined }, { items: undefined, loaded: 3, total: 10000 });
  assert.equal(loadingText(partialList(staging, false)), '3 of about 10,000…');
  // The same object twice (a page boundary moved) counts once.
  stage(staging, { type: 'items', items: [pod(3), pod(4)] }, key);
  assert.equal(partialList(staging, false).loaded, 4);
  // A chunk in the middle of a page carries no remaining: it counts the last estimate down instead of
  // dropping it, so the count does not flicker to "Loading 4…" (seen in the 10,000-pod e2e phase).
  assert.equal(partialList(staging, false).total, 9999);
  assert.equal(loadingText(partialList(staging, false)), '4 of about 9,999…');
  // A server that never gives an estimate.
  const plain = createStaging(); stage(plain, { type: 'reset' }, key); stage(plain, { type: 'items', items: [pod(1)] }, key);
  assert.equal(partialList(plain, false).total, null, 'no remaining at all gives no estimate');
  assert.equal(loadingText(partialList(plain, false)), 'Loading 1…');
  // A complete list on screen stays there while a relist arrives.
  assert.equal(partialList(staging, true), null);
  stage(staging, { type: 'reset' }, key);
  assert.equal(staging.map.size, 0);
  assert.equal(stage(staging, { type: 'status', state: 'live' }, key), false);
});

test('a context that came to mean another cluster: every object goes, and the view says it is loading', () => {
  const change = letGo(new Map([['u1', pod(1)], ['u2', pod(2)]]));
  assert.deepEqual([...change.deleted], ['u1', 'u2']);
  assert.equal(change.map.size, 0);
  assert.equal(change.moved, true, 'an empty list of the new cluster is not marked');
  assert.equal(loadingText(NOTHING_YET), 'Loading…');
});
