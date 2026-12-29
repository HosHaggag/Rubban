// The text typed into a YAML editor and not applied yet.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

installFakeBrowser();
const { el } = await import('./kit.js');
const { draftKey, createKey, textDraft } = await import('./drafts.js');

const textOf = node => node.textContent || node.children.map(textOf).join('');
const selected = (context, uid) => ({ context, resource: 'deployments', namespace: 'shop', name: 'web', item: { metadata: { uid, name: 'web' } } });
function open(key, loaded) {
  const editor = el('textarea', { value: loaded }); const draft = textDraft(key, editor);
  return { ...draft, text: () => editor.value, says: () => textOf(draft.note), type: text => { editor.value = text; editor.dispatch('input'); }, discard: () => [...draft.note.walk()].find(node => node.tagName === 'BUTTON').dispatch('click') };
}

test('an unapplied edit is back in the editor, with a way to be rid of it', () => {
  const key = draftKey(selected('dev', 'u-1'), 'yaml');
  open(key, 'replicas: 1').type('replicas: 2');
  const again = open(key, 'replicas: 1');
  assert.equal(again.text(), 'replicas: 2');
  assert.equal(again.says(), 'Your unsaved edit is back.Discard');
  assert.match(open(key, 'replicas: 5').says(), /The object has changed in the cluster/);
  const last = open(key, 'replicas: 1'); last.discard();
  assert.equal(last.text(), 'replicas: 1');
  assert.equal(last.says(), '');
  assert.equal(open(key, 'replicas: 1').says(), '');
});

test('an edit that was applied, or typed back, is no draft', () => {
  const key = draftKey(selected('dev', 'u-2'), 'yaml');
  const first = open(key, 'replicas: 1'); first.type('replicas: 2'); first.saved('replicas: 2');
  assert.equal(open(key, 'replicas: 2').says(), '');
  const second = open(key, 'replicas: 2'); second.type('replicas: 3'); second.type('replicas: 2');
  assert.equal(open(key, 'replicas: 2').says(), '');
  const third = open(key, 'replicas: 2'); third.type('replicas: 4'); third.saved('replicas: 3');
  assert.equal(open(key, 'replicas: 3').text(), 'replicas: 4', 'typed while the text before it was applied');
});

test('an edit belongs to one object of one cluster', () => {
  open(draftKey(selected('dev', 'u-3'), 'yaml'), 'a').type('b');
  for (const other of [draftKey(selected('prod', 'u-3'), 'yaml'), draftKey(selected('dev', 'u-4'), 'yaml'), draftKey(selected('dev', 'u-3'), 'data')]) assert.equal(open(other, 'a').text(), 'a');
});

test('the text of Create belongs to the namespace and the template it was typed for', () => {
  const key = (namespace, kind, context = 'dev') => createKey({ context, namespace }, kind);
  open(key('ns-01'), '').type('kind: ConfigMap');
  for (const other of [key('ns-02'), key(''), key('ns-01', 'Service'), key('ns-01', '', 'prod')]) assert.equal(open(other, '').text(), '');
  assert.equal(open(key('ns-01'), '').text(), 'kind: ConfigMap');
});
