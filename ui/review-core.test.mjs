import test from 'node:test';
import assert from 'node:assert/strict';
import { runReview } from './review-core.js';

const yaml = 'apiVersion: v1\nkind: ConfigMap\n';

test('an answer for the text in the editor is shown', async () => {
  const out = await runReview({ yaml, request: async () => ({ diff: '', changed: false }), current: () => yaml });
  assert.deepEqual(out, { kind: 'answer', answer: { diff: '', changed: false } });
});

test('a failed review ends with its reason, not with "Asking the cluster…"', async () => {
  const out = await runReview({ yaml, request: async () => { throw Object.assign(new Error("Invalid YAML: yaml: line 5: did not find expected ',' or ']'"), { status: 400 }); }, current: () => yaml });
  assert.deepEqual(out, { kind: 'error', message: "Invalid YAML: yaml: line 5: did not find expected ',' or ']'" });
});

test('an answer or a failure for text that was edited meanwhile is stale', async () => {
  let text = yaml;
  const edit = () => { text += 'data: {}\n'; };
  assert.deepEqual(await runReview({ yaml, request: async () => { edit(); return {}; }, current: () => text }), { kind: 'stale' });
  text = yaml;
  assert.deepEqual(await runReview({ yaml, request: async () => { edit(); throw new Error('x'); }, current: () => text }), { kind: 'stale' });
});
