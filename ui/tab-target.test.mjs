import test from 'node:test';
import assert from 'node:assert/strict';
import { tabForCluster, tabKey, opensIn } from './tab-target.js';

const tabs = [{ id: 'a', context: 'prod' }, { id: 'b', context: 'staging' }, { id: 'c', context: 'prod' }];

test('a result in another cluster goes to a tab of that cluster, never by rewriting the tab in front (T-016)', () => {
  assert.equal(tabForCluster(tabs, 'prod', 'b'), 'a', 'from the staging tab, a prod result opens in the prod tab');
  assert.equal(tabForCluster(tabs, 'prod', 'c'), 'c', 'the active tab is kept when it already shows the cluster');
  assert.equal(tabForCluster(tabs, 'dev', 'b'), null, 'a cluster with no tab gets a new one');
  assert.equal(tabForCluster([], 'prod', null), null);
});

test('tab keys do nothing while a dialog is open, so a dialog never ends up in front of another cluster', () => {
  const key = (k, extra = {}) => ({ key: k, ctrlKey: true, metaKey: false, shiftKey: false, ...extra });
  assert.equal(tabKey(key('Tab'), false), 'next');
  assert.equal(tabKey(key('Tab', { shiftKey: true }), false), 'previous');
  assert.equal(tabKey(key('PageUp'), false), 'previous');
  assert.equal(tabKey(key('PageDown'), false), 'next');
  assert.equal(tabKey(key('t'), false), 'new');
  assert.equal(tabKey(key('w'), false), 'close');
  assert.equal(tabKey(key('t', { ctrlKey: false, metaKey: true }), false), 'new');
  assert.equal(tabKey(key('k'), false), null);
  assert.equal(tabKey(key('Tab', { ctrlKey: false }), false), null, 'plain Tab moves focus');
  for (const k of ['Tab', 'PageUp', 'PageDown', 't', 'w']) assert.equal(tabKey(key(k), true), 'blocked', k);
  assert.equal(tabKey(key('k'), true), null);
});

test('details asked for one cluster do not open after another cluster came to the front', () => {
  assert.equal(opensIn('prod', 'prod'), true);
  assert.equal(opensIn('prod', 'staging'), false);
  assert.equal(opensIn(undefined, 'staging'), true, 'single-cluster views do not name one');
});
