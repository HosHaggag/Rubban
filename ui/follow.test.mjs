import test from 'node:test';
import assert from 'node:assert/strict';
import { feedFor, newsOf } from './follow.js';

const deployment = { context: 'dev', namespace: 'shop', resource: 'deployments', name: 'api' };

test('the details share a feed that carries their object, of all namespaces or of its own', () => {
  const open = (...feeds) => (...feed) => feeds.includes(feed.join('/'));
  assert.deepEqual(feedFor(deployment, open('dev/*/deployments', 'dev/shop/deployments')), { context: 'dev', resource: 'deployments', namespace: '*' });
  assert.deepEqual(feedFor(deployment, open('dev/shop/deployments')), { context: 'dev', resource: 'deployments', namespace: 'shop' });
});

test('without such a feed the object gets a watch of its own, which is not kept afterwards', () => {
  assert.deepEqual(feedFor(deployment, () => false), { context: 'dev', resource: 'deployments', namespace: 'shop', fieldSelector: 'metadata.name=api', keep: false });
  assert.deepEqual(feedFor({ context: 'dev', namespace: '', resource: 'nodes', name: 'node-01' }, () => false), { context: 'dev', resource: 'nodes', namespace: '*', fieldSelector: 'metadata.name=node-01', keep: false });
});

const at = resourceVersion => ({ metadata: { uid: 'u1', resourceVersion } });
const batch = (item, { changed = [], deleted = [] } = {}) => ({ map: new Map(item ? [['u1', item]] : []), changed: new Set(changed), deleted: new Set(deleted) });

test('a later version of the object is news, another object of the feed is not', () => {
  assert.equal(newsOf(at('10'), 'u1', batch(at('11'), { changed: ['u1'] })).metadata.resourceVersion, '11');
  assert.equal(newsOf(at('10'), 'u1', batch(at('11'), { changed: ['u2'] })), null, 'a batch about something else');
  assert.equal(newsOf(at('10'), 'u1', batch(at('10'), { changed: ['u1'] })), null, 'read after the change already');
  assert.equal(newsOf(at('10'), 'u1', batch(null, { deleted: ['u1'] })), 'deleted');
});

test('the first batch counts when the object changed since it was read, never when it is older', () => {
  assert.equal(newsOf(at('10'), 'u1', batch(at('11')), true).metadata.resourceVersion, '11');
  assert.equal(newsOf(at('10'), 'u1', batch(at('9')), true), null);
  assert.equal(newsOf(at('10'), 'u1', batch(null), true), null, 'a list that does not have it yet');
  assert.equal(newsOf(at('9007199254740993'), 'u1', batch(at('9007199254740992')), true), null, 'past what a number holds');
  assert.ok(newsOf(at('a1'), 'u1', batch(at('a2')), true), 'versions that are not numbers');
});
