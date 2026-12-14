import test from 'node:test';
import assert from 'node:assert/strict';
import { tabForCluster } from './tab-target.js';

const tabs = [{ id: 'a', context: 'prod' }, { id: 'b', context: 'staging' }, { id: 'c', context: 'prod' }];

test('a result in another cluster goes to a tab of that cluster, never by rewriting the tab in front (T-016)', () => {
  assert.equal(tabForCluster(tabs, 'prod', 'b'), 'a', 'from the staging tab, a prod result opens in the prod tab');
  assert.equal(tabForCluster(tabs, 'prod', 'c'), 'c', 'the active tab is kept when it already shows the cluster');
  assert.equal(tabForCluster(tabs, 'dev', 'b'), null, 'a cluster with no tab gets a new one');
  assert.equal(tabForCluster([], 'prod', null), null);
});
