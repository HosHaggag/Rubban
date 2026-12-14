// docs/diagnosis.md lists every finding the Diagnosis can give. This fails when a module gains a
// finding code the page does not mention, so the catalogue cannot drift from the code.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const MODULES = ['diagnose.js', 'diagnose-objects.js', 'cronjobs-core.js', 'diagnosis-view.js'];
const read = name => readFileSync(new URL(name, import.meta.url), 'utf8');

// The codes a module can produce: every quoted literal in a `code:` value (a ternary gives two), and
// for a template such as `node-${type}`, each key of the table it is built from (`MemoryPressure: [`).
export function findingCodes(source) {
  const codes = new Set();
  for (const [, value] of source.matchAll(/\bcode: ([^,}]+)/g)) {
    for (const [, literal] of value.matchAll(/'([a-z][a-z-]*)'/g)) codes.add(literal);
    const template = value.match(/^`([a-z-]+)\$\{/);
    if (template) for (const [, key] of source.matchAll(/\b([A-Z]\w+Pressure): \[/g)) codes.add(template[1] + key);
  }
  return codes;
}

test('every Diagnosis finding code is in docs/diagnosis.md', () => {
  const page = read('../docs/diagnosis.md');
  const listed = new Set([...page.matchAll(/^\| `([A-Za-z-]+)` \|/gm)].map(m => m[1]));
  const missing = [];
  for (const name of MODULES) for (const code of findingCodes(read(name))) if (!listed.has(code)) missing.push(`${code} (${name})`);
  assert.deepEqual(missing, [], 'add a row for each to docs/diagnosis.md');
});

test('the code reader finds literals, ternaries and the node pressure template', () => {
  const source = "x.push({ code: 'image', title }); y = { code: last ? 'oom' : 'crashloop' }; const P = { MemoryPressure: ['a'], PIDPressure: ['b'] }; z({ code: `node-${type}`, title });";
  assert.deepEqual([...findingCodes(source)].sort(), ['crashloop', 'image', 'node-MemoryPressure', 'node-PIDPressure', 'oom']);
  assert.ok(findingCodes(read('diagnose.js')).size > 25, 'the real module is read');
});
