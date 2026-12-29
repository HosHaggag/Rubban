import test from 'node:test';
import assert from 'node:assert/strict';
import { placeNodes, changeCheck, setText } from './redraw.js';

// A parent that writes down which nodes leave it or are put in: whatever is not written down stayed.
function parentOf(...names) {
  const log = [];
  const node = name => ({ name, remove() { log.push(`-${name}`); parent.childNodes = parent.childNodes.filter(child => child !== this); } });
  const parent = {
    childNodes: [],
    insertBefore(child, before) { log.push(`+${child.name}`); const rest = this.childNodes.filter(other => other !== child); rest.splice(before ? rest.indexOf(before) : rest.length, 0, child); this.childNodes = rest; },
  };
  const nodes = Object.fromEntries('abcdef'.split('').map(name => [name, node(name)]));
  parent.childNodes = names.map(name => nodes[name]);
  return { log, put: (...wanted) => { log.length = 0; placeNodes(parent, wanted.map(name => nodes[name])); return parent.childNodes.map(child => child.name).join(''); } };
}

test('a redraw touches only the nodes that come, go or move', () => {
  const { log, put } = parentOf('a', 'b', 'c');
  assert.equal(put('a', 'b', 'c'), 'abc'); assert.deepEqual(log, [], 'the same nodes: nothing is taken out and put back');
  assert.equal(put('d', 'a', 'b', 'c'), 'dabc'); assert.deepEqual(log, ['+d'], 'a new entry on top moves no other');
  assert.equal(put('d', 'a', 'c', 'e'), 'dace'); assert.deepEqual(log, ['-b', '+e']);
  assert.equal(put('c', 'd', 'a', 'e'), 'cdae'); assert.deepEqual(log, ['+c'], 'one that moves up is the only one moved');
  assert.equal(put(), ''); assert.deepEqual(log, ['-c', '-d', '-a', '-e']);
});

test('a part of the page is drawn again only when it shows something else', () => {
  const changed = changeCheck();
  assert.equal(changed('notes', []), true, 'the first time');
  assert.equal(changed('notes', []), false);
  assert.equal(changed('notes', ['pods: not permitted']), true);
  assert.equal(changed('focus', ['pods: not permitted']), true, 'each part is its own');
  assert.equal(changed('notes', ['pods: not permitted']), false);
  assert.equal(changed('notes', []), true, 'back to what it was is a change too');
});

test('text is written only when it is another one', () => {
  let writes = 0; let value = 'just now';
  const node = { get textContent() { return value; }, set textContent(text) { value = text; writes++; } };
  setText(node, 'just now'); assert.equal(writes, 0);
  setText(node, '1 min ago'); assert.deepEqual([writes, value], [1, '1 min ago']);
});
