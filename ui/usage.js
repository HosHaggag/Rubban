// Live resource consumption from metrics.k8s.io (metrics-server), refreshed every 15 seconds
// for the selected cluster, plus helpers that aggregate it for pods, workloads, namespaces and nodes.
import { parseCPU, parseMemory, podResources, matchesSelector } from './format.js';

const REFRESH_MS = 15000;
const HISTORY_SAMPLES = 240; // one hour of session history at the refresh interval

// The session history: the last hour of every container and node, eight bytes a sample. Keeping each
// refresh as it was parsed took 1.3 GB at 10,000 pods with sidecars, mostly for charts nobody opened.
// A series holds CPU and memory in turn from sample number `first` to `last`, wrapping after an hour;
// NaN where a refresh did not report it.
function createHistory(max = HISTORY_SAMPLES) {
  const times = []; let next = 0; // seconds of the samples kept, and the number of the coming one
  const pods = new Map(); // "namespace/name" -> Map(container -> series)
  const nodes = new Map(); // name -> series
  const oldest = () => next - times.length;
  function write(byName, name, { cpu, memory }) {
    if (!byName.has(name)) byName.set(name, { first: next, last: next - 1, values: new Float32Array(32) });
    const series = byName.get(name);
    while (series.last < next) {
      const here = ++series.last === next; const at = ((series.last - series.first) % max) * 2;
      if (at === series.values.length) { const longer = new Float32Array(Math.min(max * 2, at * 2)); longer.set(series.values); series.values = longer; }
      series.values[at] = here ? cpu : NaN; series.values[at + 1] = here ? memory : NaN;
    }
  }
  const forget = byName => { for (const [name, series] of byName) if (series.last < oldest()) byName.delete(name); };
  return {
    get size() { return times.length; },
    pods, nodes,
    // One refresh: the parsed maps of usage per pod and per node.
    add(t, podUsage, nodeUsage) {
      for (const [key, sample] of podUsage) {
        if (!pods.has(key)) pods.set(key, new Map());
        for (const [name, value] of sample.containers.size ? sample.containers : [['', sample]]) write(pods.get(key), name, value);
      }
      for (const [name, sample] of nodeUsage) write(nodes, name, sample);
      next++; times.push(t); if (times.length > max) times.shift();
      forget(nodes);
      for (const [key, containers] of pods) { forget(containers); if (!containers.size) pods.delete(key); }
    },
    // The series added up: a [time, value] point for each sample at least one of them has.
    sum(list) {
      const from = oldest(); const cpu = times.map(() => 0); const memory = times.map(() => 0); const seen = times.map(() => false);
      for (const { first, last, values } of list) {
        for (let n = Math.max(from, first); n <= last; n++) {
          const at = ((n - first) % max) * 2;
          if (Number.isNaN(values[at])) continue;
          cpu[n - from] += values[at]; memory[n - from] += values[at + 1]; seen[n - from] = true;
        }
      }
      const points = totals => times.map((t, i) => [t, totals[i]]).filter((_, i) => seen[i]);
      return { cpu: points(cpu), memory: points(memory) };
    },
  };
}

export function createUsage({ api }) {
  let context = '';
  let pods = new Map();
  let nodes = new Map();
  let version = 0;
  let available = null;
  let message = '';
  let timer = null;
  let controller = null;
  let history = createHistory();
  let missing = {};
  const listeners = new Set();

  async function refresh() {
    if (!context) return;
    const forContext = context;
    controller?.abort();
    controller = new AbortController();
    try {
      const data = await api('/api/metrics', { query: { context: forContext, namespace: '*' }, signal: controller.signal });
      if (forContext !== context) return;
      const nextPods = new Map();
      for (const item of data.pods?.items || []) {
        const containers = new Map();
        let cpu = 0; let memory = 0;
        for (const container of item.containers || []) {
          const c = parseCPU(container.usage?.cpu) || 0; const m = parseMemory(container.usage?.memory) || 0;
          containers.set(container.name, { cpu: c, memory: m }); cpu += c; memory += m;
        }
        nextPods.set(`${item.metadata?.namespace}/${item.metadata?.name}`, { cpu, memory, containers, timestamp: item.timestamp, source: item.source || 'metrics-server' });
      }
      const nextNodes = new Map();
      for (const item of data.nodes?.items || []) nextNodes.set(item.metadata?.name, { cpu: parseCPU(item.usage?.cpu) || 0, memory: parseMemory(item.usage?.memory) || 0, timestamp: item.timestamp, source: item.source || 'metrics-server' });
      pods = nextPods; nodes = nextNodes; missing = data.missingNodes || {};
      if (nextPods.size || nextNodes.size) history.add(Date.now() / 1000, nextPods, nextNodes);
      available = nextPods.size > 0 || nextNodes.size > 0;
      message = available ? '' : (data.warnings || []).join(' · ') || 'metrics.k8s.io returned no samples';
    } catch (error) {
      if (error.name === 'AbortError' || forContext !== context) return;
      available = false; message = error.message;
    }
    version++;
    for (const listener of [...listeners]) { try { listener(); } catch { /* Keep other views updating. */ } }
  }

  return {
    setContext(next) {
      if (next === context) return;
      context = next; pods = new Map(); nodes = new Map(); missing = {}; history = createHistory(); available = null; message = ''; version++;
      clearInterval(timer); timer = null; controller?.abort();
      if (context) { refresh(); timer = setInterval(refresh, REFRESH_MS); }
    },
    refresh,
    onChange(listener, signal) { if (signal?.aborted) return () => {}; listeners.add(listener); signal?.addEventListener('abort', () => listeners.delete(listener), { once: true }); return () => listeners.delete(listener); },
    get version() { return version; },
    get available() { return available; },
    get message() { return message; },
    pod(item) { return pods.get(`${item?.metadata?.namespace}/${item?.metadata?.name}`) || null; },
    node(name) { return nodes.get(name) || null; },
    // Why a node has no usage (metrics-server left it out and the kubelet could not be read).
    nodeMissing(name) { return missing[name] || ''; },
    get nodes() { return nodes; },
    get pods() { return pods; },
    // Session history (since this cluster was selected) for a set of pods or one node.
    history: podList => history.sum(podList.flatMap(pod => [...(history.pods.get(`${pod.metadata?.namespace}/${pod.metadata?.name}`)?.values() || [])])),
    // History for pods whose "namespace/name" key satisfies the predicate.
    historyWhere: predicate => history.sum([...history.pods].filter(([key]) => { const slash = key.indexOf('/'); return predicate(key.slice(0, slash), key.slice(slash + 1)); }).flatMap(([, containers]) => [...containers.values()])),
    containerHistory: (pod, container) => history.sum([history.pods.get(`${pod.metadata?.namespace}/${pod.metadata?.name}`)?.get(container)].filter(Boolean)),
    nodeHistory: name => history.sum([history.nodes.get(name)].filter(Boolean)),
    clusterHistory: (filter = () => true) => history.sum([...history.nodes].filter(([name]) => filter(name)).map(([, series]) => series)),
    get samples() { return history.size; },
    // Totals for a set of pods: usage plus requests and limits declared in their specs.
    summarize(podList) {
      const total = { cpu: 0, memory: 0, cpuRequest: 0, memoryRequest: 0, cpuLimit: 0, memoryLimit: 0, cpuLimitMissing: false, memoryLimitMissing: false, measured: 0, pods: podList.length };
      for (const pod of podList) {
        const usage = pods.get(`${pod.metadata?.namespace}/${pod.metadata?.name}`);
        if (usage) { total.cpu += usage.cpu; total.memory += usage.memory; total.measured++; }
        if (['Succeeded', 'Failed'].includes(pod.status?.phase)) continue;
        const r = podResources(pod);
        total.cpuRequest += r.cpuRequest; total.memoryRequest += r.memoryRequest; total.cpuLimit += r.cpuLimit; total.memoryLimit += r.memoryLimit;
        total.cpuLimitMissing ||= r.cpuLimitMissing; total.memoryLimitMissing ||= r.memoryLimitMissing;
      }
      return total;
    },
  };
}

// Pods selected by a workload (same namespace, label selector match), with Job/CronJob handling.
export function podsForWorkload(workload, podList, { kind } = {}) {
  const namespace = workload.metadata?.namespace;
  const k = kind || workload.kind;
  if (k === 'CronJob') return [];
  if (k === 'Node') return podList.filter(pod => pod.spec?.nodeName === workload.metadata?.name);
  const selector = k === 'Service' ? workload.spec?.selector : workload.spec?.selector;
  if (!selector) return [];
  return podList.filter(pod => pod.metadata?.namespace === namespace && matchesSelector(selector, pod.metadata?.labels || {}));
}

// Groups pods by namespace for cheaper repeated selector matching.
export function indexPods(podList) {
  const byNamespace = new Map();
  for (const pod of podList) {
    const ns = pod.metadata?.namespace || '';
    if (!byNamespace.has(ns)) byNamespace.set(ns, []);
    byNamespace.get(ns).push(pod);
  }
  return {
    all: podList,
    inNamespace: ns => byNamespace.get(ns) || [],
    forWorkload(workload) {
      if (workload.kind === 'Node') return podList.filter(pod => pod.spec?.nodeName === workload.metadata?.name);
      const selector = workload.spec?.selector;
      if (!selector) return [];
      return (byNamespace.get(workload.metadata?.namespace || '') || []).filter(pod => matchesSelector(selector, pod.metadata?.labels || {}));
    },
  };
}

// The n items with the largest value, largest first, in one pass: sorting thousands of pods to keep
// ten, with a lookup per comparison, was most of the Overview's cost on a big cluster.
export function topBy(items, valueOf, n = 10) {
  const top = [];
  for (const item of items) {
    const value = valueOf(item);
    if (!Number.isFinite(value)) continue;
    if (top.length === n && value <= top[n - 1].value) continue;
    let at = top.length;
    while (at > 0 && top[at - 1].value < value) at--;
    top.splice(at, 0, { item, value });
    if (top.length > n) top.pop();
  }
  return top.map(entry => entry.item);
}
