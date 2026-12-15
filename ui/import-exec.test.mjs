import test from 'node:test';
import assert from 'node:assert/strict';
import { execNotice, execMark } from './import-exec.js';

const entry = { exec: [
  { contexts: ['demo-eks'], line: 'aws eks get-token --cluster-name demo', known: true },
  { contexts: ['odd-one', 'odd-two'], line: '/tmp/run-me.sh -c curl x | sh', known: false },
] };

test('an import that runs programs says which, for which contexts, and marks unknown ones', () => {
  const notice = execNotice(entry);
  assert.equal(notice.unknown, true);
  assert.equal(notice.text, 'Opening “demo-eks” runs “aws eks get-token --cluster-name demo” to get credentials. Opening “odd-one” or “odd-two” runs an unknown program, “/tmp/run-me.sh -c curl x | sh”, to get credentials. Remove this import if you do not expect that.');
  assert.equal(execNotice({ exec: [] }), null);
  assert.equal(execNotice({}), null);
  assert.equal(execNotice({ exec: [entry.exec[0]] }).unknown, false);
});

test('the Source cell names the program of that context only', () => {
  assert.deepEqual(execMark(entry, 'demo-eks'), { label: 'runs aws', title: 'Opening this cluster runs: aws eks get-token --cluster-name demo', unknown: false });
  assert.equal(execMark(entry, 'odd-two').label, 'runs run-me.sh (unknown program)');
  assert.equal(execMark(entry, 'plain'), null);
  assert.equal(execMark(null, 'x'), null);
});
