import test from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { shellArg } from './shell.js';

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
  // A JSON argument may hold double quotes, never a single quote.
  assert.equal(shellArg('{"a":1}', 'patch', { json: true }), `'{"a":1}'`);
  assert.throws(() => shellArg(`{"a":"it's"}`, 'patch', { json: true }), /Not copied/);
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
