// The style sheets as files: a browser reports nothing when one is broken, it only draws less of it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';

const here = new URL('.', import.meta.url);

test('every block of a style sheet is closed, so that no media query takes in the rest of the file', () => {
  for (const name of readdirSync(here).filter(name => name.endsWith('.css'))) {
    const text = readFileSync(new URL(name, here), 'utf8').replace(/\/\*[^]*?\*\/|"[^"\n]*"|'[^'\n]*'/g, found => found.replace(/[^\n]/g, ' '));
    const open = [];
    text.split('\n').forEach((line, index) => { for (const char of line) { if (char === '{') open.push(index + 1); else if (char === '}') assert.ok(open.pop(), `${name}:${index + 1} closes a block that is not open`); } });
    assert.deepEqual(open, [], `${name}: the blocks opened on these lines are never closed`);
  }
});
