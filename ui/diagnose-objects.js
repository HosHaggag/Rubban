// The Diagnosis of things that are not pods: nodes, Services, Ingresses, volume claims that stay
// Pending and HorizontalPodAutoscalers. Pure: every finding rests on fields and messages Kubernetes
// reports, and says what is known rather than guessing.
const time = value => { const t = Date.parse(value); return Number.isFinite(t) ? t : NaN; };
const since = (value, now) => { const t = time(value); if (!Number.isFinite(t)) return ''; const m = Math.max(0, Math.round((now - t) / 60000)); return m < 90 ? `${m} min` : m < 2880 ? `${Math.round(m / 60)} h` : `${Math.round(m / 1440)} days`; };
const condition = (item, type) => (item?.status?.conditions || []).find(c => c.type === type);
const podReady = pod => pod?.status?.phase === 'Running' && (pod.status.conditions || []).some(c => c.type === 'Ready' && c.status === 'True');

// The workload a pod belongs to: a Deployment through its ReplicaSet (named <deployment>-<pod-template-hash>), else its owner.
export function workloadOf(pod) {
  const owner = (pod?.metadata?.ownerReferences || []).find(ref => ref.controller) || (pod?.metadata?.ownerReferences || [])[0];
  if (!owner) return null;
  const hash = pod.metadata.labels?.['pod-template-hash'];
  if (owner.kind === 'ReplicaSet' && hash && owner.name.endsWith(`-${hash}`)) return { kind: 'Deployment', name: owner.name.slice(0, -hash.length - 1), namespace: pod.metadata.namespace };
  return { kind: owner.kind, name: owner.name, namespace: pod.metadata.namespace };
}

// Workloads whose ready pods all run on this node: they are down, or about to be, with it.
export function blastRadius(nodeName, pods) {
  const byWorkload = new Map();
  for (const pod of pods || []) {
    if (!podReady(pod)) continue;
    const w = workloadOf(pod);
    if (!w || w.kind === 'DaemonSet' || w.kind === 'Node') continue;
    const key = `${w.kind}/${w.namespace}/${w.name}`;
    const entry = byWorkload.get(key) || { ...w, ready: 0, here: 0 };
    entry.ready++; if (pod.spec?.nodeName === nodeName) entry.here++;
    byWorkload.set(key, entry);
  }
  return [...byWorkload.values()].filter(w => w.here > 0 && w.here === w.ready).sort((a, b) => `${a.namespace}/${a.name}`.localeCompare(`${b.namespace}/${b.name}`));
}

export function diagnoseNode(node, { pods = [], now = Date.now() } = {}) {
  const findings = [];
  const name = node?.metadata?.name;
  const ready = condition(node, 'Ready');
  if (!ready || ready.status === 'Unknown') {
    findings.push({ tone: 'bad', code: 'node-unreachable', title: 'The kubelet stopped reporting', text: `${ready?.message || 'The node reports no Ready condition.'}${ready?.lastTransitionTime ? ` (${since(ready.lastTransitionTime, now)} ago)` : ''}`, hints: ['The node is down, cut off from the control plane, or its kubelet stopped. Its pods are not replaced until it has been unreachable for 5 minutes (the default tolerationSeconds), then they are evicted and recreated elsewhere.'], actions: ['events'] });
  } else if (ready.status === 'False') {
    const message = ready.message || ready.reason || '';
    const hint = /NetworkPluginNotReady|cni|network plugin/i.test(message) ? 'The container network (CNI) is not ready on this node, so no new pod can start here. Look at the CNI pods (DaemonSet) on this node.'
      : /PLEG is not healthy/i.test(message) ? 'The container runtime answers too slowly (PLEG is not healthy): often an overloaded node or a stuck runtime.'
      : 'The kubelet says the node is not ready; the message says why.';
    findings.push({ tone: 'bad', code: 'node-not-ready', title: 'Not ready', text: `${message}${ready.lastTransitionTime ? ` (${since(ready.lastTransitionTime, now)} ago)` : ''}`, hints: [hint], actions: ['events'] });
  }
  const network = condition(node, 'NetworkUnavailable');
  if (network?.status === 'True') findings.push({ tone: 'bad', code: 'node-network', title: 'Its network is not set up', text: network.message || network.reason || 'NetworkUnavailable', hints: ['Pods on this node cannot reach other nodes until the cloud route or CNI sets the network up.'], actions: ['events'] });
  const PRESSURE = { MemoryPressure: ['Memory pressure', 'The kubelet evicts pods (lowest priority and most over their requests first) until memory is free again; no new pods are placed here meanwhile.'], DiskPressure: ['Disk pressure', 'The kubelet deletes unused images and evicts pods to free disk; no new pods are placed here meanwhile. Large logs and emptyDir volumes are common causes.'], PIDPressure: ['Too many processes', 'The node is running out of process IDs; the kubelet evicts pods. A container that forks without end is the usual cause.'] };
  for (const [type, [title, hint]] of Object.entries(PRESSURE)) {
    const c = condition(node, type);
    if (c?.status === 'True') findings.push({ tone: 'warn', code: `node-${type}`, title, text: c.message || type, hints: [hint], actions: ['events'] });
  }
  if (node?.spec?.unschedulable) findings.push({ tone: 'warn', code: 'node-cordoned', title: 'Cordoned', text: 'No new pods are placed on this node; the ones already there keep running.', hints: ['Uncordon it when maintenance is done.'], actions: [] });
  if (findings.some(f => f.tone === 'bad' || f.code.startsWith('node-') && f.code !== 'node-cordoned')) {
    const down = blastRadius(name, pods);
    if (down.length) findings.push({ tone: findings.some(f => f.tone === 'bad') ? 'bad' : 'warn', code: 'node-blast', title: `${down.length} workload${down.length === 1 ? ' has' : 's have'} every ready pod here`, text: down.slice(0, 8).map(w => `${w.kind} ${w.namespace}/${w.name} (${w.ready} ready)`).join(', ') + (down.length > 8 ? `, and ${down.length - 8} more` : '') + '.', hints: ['These are down, or will be, while this node is. Spread them with more replicas and a topology spread constraint or pod anti-affinity.'], actions: [] });
  }
  return findings;
}
