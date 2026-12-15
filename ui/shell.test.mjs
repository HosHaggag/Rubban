import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { flowYAML, shellArg, unplainValue } from './shell.js';

const has = shell => { try { execFileSync(shell, ['-c', 'exit 0'], { stdio: 'ignore' }); return true; } catch { return false; } };

// Names a kubeconfig from someone else could hold. Each must come back from the shell as one argument,
// unchanged, and nothing else may run.
const HOSTILE = ['prod eu', '$(touch pwned)', '`touch pwned`', 'a;touch pwned', 'a&&touch pwned', 'a|cat', '$HOME', '${IFS}', '*', '~root', 'a\\b', '{a,b}', '!!', '#x', 'a>b', '@splat', 'x,y', '-foo.bar', 'Ünïcode', 'a$b'];

test('plain tokens stay bare, everything else is single-quoted', () => {
  assert.equal(shellArg('prod-eu', 'context name', { prefix: '--context=' }), '--context=prod-eu');
  assert.equal(shellArg('gke_proj_me-central2_prod', 'context name', { prefix: '--context=' }), '--context=gke_proj_me-central2_prod');
  assert.equal(shellArg('arn:aws:eks:eu-west-1:1:cluster/prod'), 'arn:aws:eks:eu-west-1:1:cluster/prod');
  assert.equal(shellArg('prod eu', 'context name', { prefix: '--context=' }), "'--context=prod eu'");
  assert.equal(shellArg('my.cluster', 'context name', { prefix: '--context=' }), "'--context=my.cluster'", 'PowerShell splits -a.b');
  assert.equal(shellArg('api.v1'), 'api.v1');
  assert.equal(shellArg('cpu=1,memory=2Gi', 'requests', { prefix: '--requests=' }), "'--requests=cpu=1,memory=2Gi'", 'PowerShell reads a bare comma as an array');
  assert.equal(shellArg(''), "''");
  assert.equal(shellArg('@x'), "'@x'");
});

test('a value single quotes cannot hold in every shell is refused with the reason', () => {
  for (const value of ["it's", 'a‘b', 'a’; calc; ’', 'a‚b', 'a‛b', 'a\nkubectl delete ns prod', 'a\rb', 'a\tb', 'a\u0000b', 'a\u001b[2Kb', 'a\u202eb', 'a\u200bb', 'a\u2028b', 'a"b']) {
    assert.throws(() => shellArg(value, 'context name', { prefix: '--context=' }), /^Error: Not copied: the context name ".*" contains a quote, line break or control character/s, JSON.stringify(value));
  }
  // The refusal shows invisible characters escaped, so the user can see what is there.
  assert.throws(() => shellArg('a\u202eb', 'context name'), /a\\u202eb/);
  assert.throws(() => shellArg('a\nb', 'context name'), /a\\nb/);
  // No argument holds a double quote, JSON included: Windows PowerShell 5.1 passes it on unescaped (T-037).
  assert.throws(() => shellArg('{"a":1}', 'patch'), /Not copied/);
});

test('a value with a space and a trailing backslash is refused: PowerShell 5.1 would pass the backslash as escaping its closing quote', () => {
  for (const value of ['a b\\', 'a b\\\\', 'a\u00a0b\\', 'a\u3000b\\']) {
    assert.throws(() => shellArg(value, 'context name', { prefix: '--context=' }), /^Error: Not copied: the context name ".*" holds a space and ends with a backslash/, JSON.stringify(value));
  }
  // Without a space PowerShell adds no quotes, so the backslash reaches kubectl as it is.
  assert.equal(shellArg('a\\', 'context name', { prefix: '--context=' }), "'--context=a\\'");
  assert.equal(shellArg('a b\\c', 'context name', { prefix: '--context=' }), "'--context=a b\\c'");
});

// PowerShell is not on the test machines; its rules are the comments in shell.js and the cases above.
for (const shell of ['bash', 'zsh', 'dash']) {
  test(`hostile values stay one argument in ${shell}`, { skip: !has(shell) && `${shell} is not installed` }, () => {
    const dir = mkdtempSync(join(tmpdir(), 'shellarg-'));
    try {
      for (const value of HOSTILE) {
        const token = shellArg(value, 'context name', { prefix: '--context=' });
        const out = execFileSync(shell, ['-c', `set -- ${token}; printf '%s:%s' "$#" "$1"`], { encoding: 'utf8', cwd: dir });
        assert.equal(out, `1:--context=${value}`, `${shell}: ${JSON.stringify(value)}`);
      }
      assert.deepEqual(readdirSync(dir), [], 'nothing ran');
    } finally { rmSync(dir, { recursive: true, force: true }); }
  });
}

test('flowYAML writes plain words without quotes and refuses anything else', () => {
  assert.equal(flowYAML({ spec: { replicas: 2, paused: false, list: ['a', 'b/c'], none: null, empty: {}, memory: '384Mi' } }), '{spec: {replicas: 2, paused: false, list: [a, b/c], none: null, empty: {}, memory: 384Mi}}');
  for (const bad of ['yes', 'Off', '~', 'null', '1', '1.5', '0x1F', '1e3', '2026-12-15', '.5', 'a b', 'a:b', 'a"b', "a'b", 'a#b', '-a', '', 'ü']) {
    assert.equal(flowYAML({ a: bad }), null, JSON.stringify(bad));
    assert.equal(unplainValue({ ok: 'x', a: [bad] }), bad);
  }
  assert.equal(flowYAML({ 'a b': 1 }), null);
  assert.equal(flowYAML({ a: Infinity }), null);
});
