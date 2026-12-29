// The table of the UI kit under live updates: what the mouse or the keyboard is on stays the same element.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

installFakeBrowser();
const { table, button } = await import('./kit.js');

const textOf = node => node.textContent || node.children.map(textOf).join('');
const pod = (name, tone, version = '1') => ({ tone, metadata: { uid: name, name, resourceVersion: version } });
const facets = [{ id: 'good', label: 'Running', tone: 'good', test: item => item.tone === 'good' }, { id: 'bad', label: 'Failing', tone: 'bad', test: item => item.tone === 'bad' }];
function list(items) {
  const deleted = [];
  const view = table([], [{ id: 'name', title: 'Name', render: item => item.metadata.name }], null, { key: item => item.metadata.uid, facets, bulk: (chosen, clear) => button(`Delete ${chosen.length}`, () => { deleted.push(...chosen.map(item => item.metadata.name)); clear(); }) });
  view.update(items);
  const all = className => [...view.walk()].filter(node => node.className.split(' ')[0] === className);
  return { view, deleted,
    chips: () => all('facet'), chosen: () => all('facet').filter(node => node.className.includes(' active')).map(textOf),
    bulk: () => all('bulk-bar')[0].children, rows: () => [...view.walk()].filter(node => node.dataset.key),
    tick: name => { const row = [...view.walk()].find(node => node.dataset.key === name); row._check.checked = true; row._check.dispatch('change', { target: row._check }); } };
}

test('health chips stay the same buttons while the list changes, with new counts', () => {
  const pods = list([pod('a', 'good'), pod('b', 'bad')]);
  const before = pods.chips();
  assert.deepEqual(before.map(textOf), ['All2', 'Running1', 'Failing1']);
  pods.view.update([pod('a', 'good', '2'), pod('b', 'bad'), pod('c', 'bad')]);
  assert.deepEqual(pods.chips().map(textOf), ['All3', 'Running1', 'Failing2']);
  assert.ok(pods.chips().every((chip, index) => chip === before[index]), 'a button replaced under the mouse gets no click');
  before[2].dispatch('click');
  assert.deepEqual(pods.chosen(), ['Failing2']);
  assert.deepEqual(pods.rows().map(node => node.dataset.key), ['b', 'c']);
  assert.equal(before[2].getAttribute('aria-pressed'), 'true');
  pods.view.update([pod('a', 'good', '3'), pod('b', 'bad')]);
  assert.deepEqual(pods.chosen(), ['Failing1'], 'the filter stays');
  before[2].dispatch('click');
  assert.deepEqual(pods.chosen(), ['All2']);
});

test('the bulk actions are drawn again for another selection, not for a live update', () => {
  const pods = list([pod('a', 'good'), pod('b', 'bad'), pod('c', 'bad')]);
  pods.tick('a'); pods.tick('b');
  const before = [...pods.bulk()];
  assert.deepEqual(before.map(textOf), ['2 selected', 'Delete 2', 'Clear']);
  pods.view.update([pod('a', 'good', '2'), pod('b', 'bad', '2'), pod('c', 'bad')]);
  assert.ok(pods.bulk().every((node, index) => node === before[index]), 'the same buttons');
  pods.tick('c');
  assert.deepEqual(pods.bulk().map(textOf), ['3 selected', 'Delete 3', 'Clear']);
  pods.view.update([pod('a', 'good', '2'), pod('c', 'bad')]);
  assert.deepEqual(pods.bulk().map(textOf), ['2 selected', 'Delete 2', 'Clear'], 'a row that is gone leaves the selection');
  pods.bulk()[1].dispatch('click');
  assert.deepEqual(pods.deleted, ['a', 'c']);
  assert.equal(pods.bulk().length, 0);
});
