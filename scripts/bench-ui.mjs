#!/usr/bin/env node
// Micro-benchmarks of the browser code's hot path with 2,000 pods, run in Node (no DOM):
//
//   node scripts/bench-ui.mjs [pods=2000]
//
// Each line is the median of repeated runs, in milliseconds, of one operation over the whole list:
// the script work behind a watch batch, a page open or a filter keystroke. See docs/perf.md.

import { performance } from 'node:perf_hooks';
import { podResources } from '../ui/format.js';
import { healthTone, healthFacets } from '../ui/health.js';
import { statusOf } from '../ui/status.js';
import { windowRange } from '../ui/virtual.js';

const POD_COUNT = Number(process.argv[2]) || 2000;

// The same shapes as livetest.Pod on the Go side.
export function makePod(i, resourceVersion = 1000 + i) {
  const namespace = `ns-${String(i % 20).padStart(2, '0')}`;
  const app = `app-${i % 37}`;
  const restarts = i % 12 === 0 ? i % 7 : 0;
  let phase = 'Running'; let ready = true; let state = { running: { startedAt: '2026-11-01T08:00:00Z' } };
  if (i % 40 === 0) { ready = false; state = { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 5m0s restarting failed container' } }; } else if (i % 60 === 0) { phase = 'Pending'; ready = false; state = { waiting: { reason: 'ContainerCreating' } }; }
  const container = (name, cpu, memory) => ({ name, image: `registry.example/${name}:1.4.${i % 9}`, resources: { requests: { cpu, memory }, limits: { cpu: '500m', memory: '512Mi' } }, env: [{ name: 'APP', value: app }] });
  const status = name => ({ name, ready, restartCount: restarts, image: `registry.example/${name}:1.4.${i % 9}`, started: ready, state, lastState: {} });
  return {
    apiVersion: 'v1', kind: 'Pod',
    metadata: { name: `${app}-7c66c444db-${String(i).padStart(5, '0')}`, namespace, uid: `uid-${String(i).padStart(5, '0')}`, resourceVersion: String(resourceVersion), creationTimestamp: '2026-11-01T08:00:00Z',
      labels: { app, 'app.kubernetes.io/name': app, 'app.kubernetes.io/instance': `${app}-${namespace}`, 'pod-template-hash': (0x5f3a1 + (i % 5)).toString(16), tier: ['web', 'worker', 'api'][i % 3] },
      ownerReferences: [{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: `${app}-7c66c444db`, uid: `rs-${namespace}-${app}`, controller: true }] },
    spec: { nodeName: `node-${String(i % 8).padStart(2, '0')}`, containers: [container(app, '100m', '128Mi'), container('istio-proxy', '100m', '128Mi')], initContainers: [container('istio-init', '10m', '40Mi')] },
    status: { phase, qosClass: 'Burstable', podIP: `172.16.${Math.floor(i / 250) % 16}.${(i % 250) + 1}`, conditions: [{ type: 'Ready', status: String(ready) }, { type: 'PodScheduled', status: 'True' }],
      containerStatuses: [status(app), status('istio-proxy')], initContainerStatuses: [{ name: 'istio-init', ready: true, restartCount: 0, state: { terminated: { exitCode: 0, reason: 'Completed' } } }] },
  };
}

export function makePods(n) { return Array.from({ length: n }, (_, i) => makePod(i)); }
const keyOf = item => item.metadata.uid;

// Median of `runs` timings of fn, each timing one call after a warm-up.
export function bench(name, fn, { runs = 15, setup = () => undefined } = {}) {
  const times = [];
  fn(setup());
  for (let i = 0; i < runs; i++) {
    const input = setup();
    const start = performance.now();
    fn(input);
    times.push(performance.now() - start);
  }
  times.sort((a, b) => a - b);
  const median = times[Math.floor(times.length / 2)];
  console.log(`${name.padEnd(66)} ${median.toFixed(2).padStart(8)} ms  (min ${times[0].toFixed(2)}, max ${times.at(-1).toFixed(2)})`);
  return median;
}

// The list order app.js applies to every watch batch.
const byNamespaceName = (a, b) => (a.metadata?.namespace || '').localeCompare(b.metadata?.namespace || '') || (a.metadata?.name || '').localeCompare(b.metadata?.name || '');

export function run() {
  console.log(`Rubban UI hot path, ${POD_COUNT.toLocaleString()} pods, Node ${process.version}\n`);
  const pods = makePods(POD_COUNT);
  const shuffled = pods.slice().sort(() => Math.random() - 0.5);

  // Feed ingestion: applying a batch of 50 upserts to the item Map and materialising the list.
  bench('feed: apply 50 upserts to the item Map and list its values', ({ map, upserts }) => { for (const item of upserts) map.set(keyOf(item), item); return [...map.values()]; },
    { setup: () => ({ map: new Map(pods.map(item => [keyOf(item), item])), upserts: Array.from({ length: 50 }, (_, i) => makePod(i * 40, 9999)) }) });

  // Ordering: the full namespace/name sort app.js applies to every batch (API order, then shuffled).
  bench('order: sort the list by namespace and name (API order)', items => items.slice().sort(byNamespaceName), { setup: () => pods });
  bench('order: sort the list by namespace and name (shuffled)', items => items.slice().sort(byNamespaceName), { setup: () => shuffled });

  // Health: the facet counts and row tones a table computes per update (three facets plus the row tone).
  const facets = healthFacets('pods');
  bench('health: facet counts + row tone over the list (4 x healthTone each)', items => { let n = 0; for (const facet of facets) for (const item of items) if (facet.test(item)) n++; for (const item of items) if (healthTone('pods', item)) n++; return n; }, { setup: () => pods });
  bench('status: statusOf over the list (Status column, sort)', items => { let n = 0; for (const item of items) n += statusOf(item)[0].length; return n; }, { setup: () => pods });

  // Resources: request/limit sums, cold (new objects, as after a watch batch) and warm (cached per object).
  bench('resources: podResources over the list, cold', items => { let total = 0; for (const item of items) total += podResources(item).cpuRequest; return total; }, { setup: () => makePods(POD_COUNT) });
  bench('resources: podResources over the list, warm', items => { let total = 0; for (const item of items) total += podResources(item).cpuRequest; return total; }, { setup: () => pods });

  // Search text, as the table builds it for a filter keystroke (then cached per object).
  bench('search: build the search text for every row', items => items.map(item => `${item.metadata?.name || ''} ${item.metadata?.namespace || ''} ${JSON.stringify(item.metadata?.labels || {})}`.toLowerCase()), { setup: () => pods });
  bench('search: filter the list by a needle (texts cached)', ({ texts, needle }) => texts.filter(text => text.includes(needle)), { setup: () => ({ texts: pods.map(item => `${item.metadata.name} ${item.metadata.namespace} ${JSON.stringify(item.metadata.labels)}`.toLowerCase()), needle: 'app-7-' }) });

  // Windowing: the row range for a scroll position, 1,000 times (one per scroll frame).
  bench('window: windowRange x 1000 scroll positions', () => { let n = 0; for (let i = 0; i < 1000; i++) n += windowRange({ count: POD_COUNT, rowHeight: 32, offset: i * 50, height: 900, overscan: 14 })[1]; return n; });
}

if (process.argv[1] && import.meta.url.endsWith(process.argv[1].split(/[\\/]/).pop())) run();
