// Which Prometheus a cluster has is asked once for every view of it: leaving the page that asked, or a
// request that never got an answer, must not leave the others with "no Prometheus".
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

installFakeBrowser();
const { state } = await import('./kit.js');
const { prometheusProvider, conditionsList } = await import('./detail-common.js');
const { trueWhenHealthy } = await import('./kinds-core.js');

const found = { provider: { namespace: 'monitoring', service: 'prometheus-operated', port: 9090 } };
// fetch as a browser does it: a request waits for its answer, and ends when its signal is aborted.
let asked = [];
globalThis.fetch = (url, { signal } = {}) => new Promise((resolve, reject) => {
  signal?.addEventListener('abort', () => reject(Object.assign(new Error('signal is aborted without reason'), { name: 'AbortError' })));
  asked.push({ answer: (body, status = 200) => resolve({ ok: status < 400, status, json: async () => body }), fail: reject });
});
const turn = () => new Promise(resolve => setTimeout(resolve, 0));

test('leaving the page while Prometheus is being looked for does not hide it from the next view', { timeout: 2000 }, async () => {
  asked = []; state.pageAbort = new AbortController();
  const overview = prometheusProvider('left'); await turn();
  state.pageAbort.abort(); state.pageAbort = new AbortController(); await turn();
  asked[0].answer(found);
  await overview;
  const next = prometheusProvider('left'); await turn();
  asked[1]?.answer(found);
  assert.deepEqual(await next, found);
  assert.equal(asked.length, 1, 'the answer that came after the page was left is used');
});

test('a request that got no answer is made again; a cluster without a Prometheus is asked once', { timeout: 2000 }, async () => {
  asked = [];
  const first = prometheusProvider('cut'); await turn(); asked[0].fail(new TypeError('Failed to fetch'));
  assert.deepEqual(await first, { provider: null, error: 'Failed to fetch' });
  const second = prometheusProvider('cut'); await turn(); asked[1].answer(found);
  assert.deepEqual(await second, found);

  asked = [];
  const none = prometheusProvider('none'); await turn(); asked[0].answer({ error: 'No Prometheus was found in this cluster.' }, 404);
  assert.equal((await none).error, 'No Prometheus was found in this cluster.');
  assert.equal((await prometheusProvider('none')).provider, null);
  assert.equal(asked.length, 1);
});

// The Conditions list of the details: which conditions are green and which are red.
const tones = (conditions, ...rest) => {
  const list = conditionsList(Object.entries(conditions).map(([type, status]) => ({ type, status })), ...rest);
  return Object.fromEntries([...list.walk()].filter(node => /^badge /.test(node.className)).map(node => [[node.textContent, ...[...node.walk()].map(part => part.textContent)].join(''), node.className.split(' ')[1]]));
};

test("a node's conditions: what node-problem-detector reports is green while False, a pressure red while True", () => {
  const node = conditions => tones(conditions, type => !trueWhenHealthy(type));
  assert.deepEqual(node({ Ready: 'True', KernelReady: 'True', EtcdIsVoter: 'True', MemoryPressure: 'False', KernelDeadlock: 'False', FrequentContainerdRestart: 'False' }),
    { Ready: 'good', KernelReady: 'good', EtcdIsVoter: 'good', MemoryPressure: 'good', KernelDeadlock: 'good', FrequentContainerdRestart: 'good' });
  assert.deepEqual(node({ Ready: 'False', KernelReady: 'False', DiskPressure: 'True', KernelDeadlock: 'True', NetworkUnavailable: 'Unknown' }),
    { Ready: 'bad', KernelReady: 'bad', DiskPressure: 'bad', KernelDeadlock: 'bad', NetworkUnavailable: 'warn' });
});

test('conditions of other kinds are green while True unless their name says otherwise', () => {
  assert.deepEqual(tones({ Available: 'True', Progressing: 'False', ReplicaFailure: 'True', ScalingLimited: 'False' }), { Available: 'good', Progressing: 'bad', ReplicaFailure: 'bad', ScalingLimited: 'good' });
});
