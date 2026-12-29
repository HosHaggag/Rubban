import test from 'node:test';
import assert from 'node:assert/strict';
import { setFlagsFromString } from 'node:v8';
import { runInNewContext } from 'node:vm';
import { createUsage } from './usage.js';

// A usage store whose /api/metrics answers what `answer` holds: { "ns/pod": { container: [cores, bytes] } }
// and { node: [cores, bytes] }. The clock moves 15 seconds per refresh.
function harness(t) {
  let answer = { pods: {}, nodes: {} }; let clock = 1_700_000_000_000;
  t.mock.method(Date, 'now', () => clock);
  const used = ([cpu, memory]) => ({ usage: { cpu: `${Math.round(cpu * 1e9)}n`, memory: String(memory) } });
  const usage = createUsage({ api: async () => ({
    pods: { items: Object.entries(answer.pods).map(([key, containers]) => ({ metadata: { namespace: key.split('/')[0], name: key.split('/')[1] }, containers: Object.entries(containers).map(([name, value]) => ({ name, ...used(value) })) })) },
    nodes: { items: Object.entries(answer.nodes).map(([name, value]) => ({ metadata: { name }, ...used(value) })) },
  }) });
  t.after(() => usage.setContext(''));
  usage.setContext('c');
  return { usage, refresh: async (pods, nodes = {}) => { answer = { pods, nodes }; clock += 15_000; await usage.refresh(); return clock / 1000; } };
}
const pod = key => ({ metadata: { namespace: key.split('/')[0], name: key.split('/')[1] } });
const rounded = series => series.map(([at, value]) => [at, Number(value.toPrecision(6))]);

test('the session history adds up the containers and pods asked for, and leaves out refreshes without them', async t => {
  const { usage, refresh } = harness(t);
  const t1 = await refresh({ 'shop/a-1': { app: [0.1, 100], side: [0.02, 10] }, 'shop/b-1': { app: [1, 1000] } }, { n1: [2, 5000], n2: [1, 3000] });
  const t2 = await refresh({ 'shop/b-1': { app: [2, 2000] } }, { n1: [3, 6000] });
  const t3 = await refresh({ 'shop/a-1': { app: [0.3, 300], side: [0.04, 30] }, 'data/b-1': { app: [5, 5000] } }, {});
  const a = usage.history([pod('shop/a-1')]);
  assert.deepEqual(rounded(a.cpu), [[t1, 0.12], [t3, 0.34]]);
  assert.deepEqual(rounded(a.memory), [[t1, 110], [t3, 330]]);
  assert.deepEqual(rounded(usage.containerHistory(pod('shop/a-1'), 'side').cpu), [[t1, 0.02], [t3, 0.04]]);
  assert.deepEqual(usage.containerHistory(pod('shop/a-1'), 'nope').cpu, []);
  assert.deepEqual(rounded(usage.historyWhere(namespace => namespace === 'shop').cpu), [[t1, 1.12], [t2, 2], [t3, 0.34]]);
  assert.deepEqual(rounded(usage.nodeHistory('n2').memory), [[t1, 3000]]);
  assert.deepEqual(rounded(usage.clusterHistory().cpu), [[t1, 3], [t2, 3]]);
  assert.deepEqual(rounded(usage.clusterHistory(name => name !== 'n2').cpu), [[t1, 2], [t2, 3]]);
  usage.setContext('another');
  assert.deepEqual(usage.history([pod('shop/a-1')]).cpu, [], 'another cluster starts empty');
});

test('the session history is the last hour, also for a pod that came late or left early', async t => {
  const { usage, refresh } = harness(t);
  const times = [];
  for (let i = 0; i < 300; i++) times.push(await refresh({ 'shop/all-1': { app: [(i + 1) / 1000, i] }, ...(i >= 290 ? { 'shop/late-1': { app: [1, 1] } } : {}), ...(i < 100 ? { 'shop/early-1': { app: [1, 1] } } : {}), ...(i < 20 ? { 'shop/gone-1': { app: [1, 1] } } : {}) }));
  assert.equal(usage.samples, 240);
  const all = rounded(usage.history([pod('shop/all-1')]).cpu);
  assert.deepEqual([all.length, all[0], all.at(-1)], [240, [times[60], 0.061], [times[299], 0.3]]);
  assert.deepEqual(['late', 'early', 'gone'].map(name => usage.history([pod(`shop/${name}-1`)]).cpu.length), [10, 40, 0]);
});

test('an hour of history takes a few megabytes, not a copy of every refresh', async t => {
  const { usage, refresh } = harness(t);
  setFlagsFromString('--expose-gc'); const gc = runInNewContext('gc');
  const held = () => { gc(); const { heapUsed, arrayBuffers } = process.memoryUsage(); return (heapUsed + arrayBuffers) / 2 ** 20; };
  const pods = i => Object.fromEntries(Array.from({ length: 1000 }, (_, p) => [`shop/pod-${p}`, { app: [(p + i) / 1000, p * 1000], side: [0.01, 5000 + i] }]));
  await refresh(pods(0));
  const before = held();
  for (let i = 1; i < 240; i++) await refresh(pods(i));
  const grown = held() - before;
  assert.equal(usage.samples, 240);
  assert.ok(grown < 20, `1,000 pods with a sidecar: ${grown.toFixed(0)} MB for an hour`); // 7; it was 100
});

test('topBy keeps the largest n in order, skipping items without a value', async () => {
  const { topBy } = await import('./usage.js');
  const items = [5, 1, 9, NaN, 7, 3, 9, 2].map((v, i) => ({ id: i, v }));
  assert.deepEqual(topBy(items, x => x.v, 3).map(x => x.v), [9, 9, 7]);
  assert.deepEqual(topBy(items, x => x.v, 3).map(x => x.id), [2, 6, 4], 'ties keep their first-seen order');
  assert.deepEqual(topBy([], x => x, 3), []);
  const many = Array.from({ length: 10000 }, (_, i) => ({ v: (i * 7919) % 10007 }));
  assert.deepEqual(topBy(many, x => x.v, 10).map(x => x.v), [...many].map(x => x.v).sort((a, b) => b - a).slice(0, 10));
});
