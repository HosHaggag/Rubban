import test from 'node:test';
import assert from 'node:assert/strict';
import { isTableDelimiter } from './markdown.js';

test('table delimiter rows: one dash per cell is enough, as on GitHub', () => {
  for (const line of ['|---|---|', '|-|:-:|', ':-|-:', '| :- | -: |', '--- | ---', '|-|']) assert.ok(isTableDelimiter(line), line);
  for (const line of ['| a | b |', 'text', '|:|', '| - x |']) assert.ok(!isTableDelimiter(line), line);
});
