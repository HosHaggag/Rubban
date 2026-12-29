import test from 'node:test';
import assert from 'node:assert/strict';
import { inputPieces, PASTE_LIMIT, terminalSize } from './terminal-core.js';

test('a paste goes out in pieces the server takes, whole and in order', () => {
  assert.deepEqual(inputPieces('ls\r'), ['ls\r']);
  assert.deepEqual(inputPieces(''), []);
  const encoder = new TextEncoder();
  for (const text of ['x'.repeat(70000), 'مرحبا '.repeat(12000), '用户'.repeat(20000), '\u001b'.repeat(40000), `a${'😀'.repeat(20000)}`]) {
    const pieces = inputPieces(text);
    assert.equal(pieces.join(''), text);
    for (const piece of pieces) {
      assert.ok(encoder.encode(piece).length <= 32 * 1024, 'the server refuses more than 32 KiB of input');
      assert.ok(encoder.encode(JSON.stringify({ type: 'input', data: piece })).length < 64 * 1024, 'the socket closes on a message over 64 KiB');
      assert.ok(piece.isWellFormed(), 'a character of two units is not cut in half');
    }
  }
  // The server holds 256 pieces for a program that is slow to read them; a longer paste would lose some.
  assert.ok(inputPieces('x'.repeat(PASTE_LIMIT)).length < 256);
});

test('a terminal is never wider, narrower, taller or shorter than the server accepts', () => {
  assert.deepEqual(terminalSize({ cols: 170, rows: 16 }), { cols: 170, rows: 16 });
  assert.deepEqual(terminalSize({ cols: 711, rows: 16 }), { cols: 500, rows: 16 }, 'a dock on a 5,120 px screen');
  assert.deepEqual(terminalSize({ cols: 12, rows: 2 }), { cols: 20, rows: 5 });
  assert.deepEqual(terminalSize({ cols: 100, rows: 400 }), { cols: 100, rows: 300 });
  // A hidden dock has no size: the terminal keeps the one it has.
  assert.equal(terminalSize(undefined), undefined);
  assert.equal(terminalSize({ cols: NaN, rows: 16 }), undefined);
});
