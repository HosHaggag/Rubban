import test from 'node:test';
import assert from 'node:assert/strict';
test('topBy keeps the largest n in order, skipping items without a value', async () => {
  const { topBy } = await import('./usage.js');
  const items = [5, 1, 9, NaN, 7, 3, 9, 2].map((v, i) => ({ id: i, v }));
  assert.deepEqual(topBy(items, x => x.v, 3).map(x => x.v), [9, 9, 7]);
  assert.deepEqual(topBy(items, x => x.v, 3).map(x => x.id), [2, 6, 4], 'ties keep their first-seen order');
  assert.deepEqual(topBy([], x => x, 3), []);
  const many = Array.from({ length: 10000 }, (_, i) => ({ v: (i * 7919) % 10007 }));
  assert.deepEqual(topBy(many, x => x.v, 10).map(x => x.v), [...many].map(x => x.v).sort((a, b) => b - a).slice(0, 10));
});
