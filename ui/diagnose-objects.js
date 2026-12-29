// The Diagnosis of things that are not pods: nodes, Services, Ingresses, volume claims that stay
// Pending and HorizontalPodAutoscalers. Pure: every finding rests on fields and messages Kubernetes
// reports, and says what is known rather than guessing.
import { elapsedText, evictionTiming, evictionText } from './diagnose.js';
const time = value => { const t = Date.parse(value); return Number.isFinite(t) ? t : NaN; };
const since = (value, now) => elapsedText(now - time(value));
const condition = (item, type) => (item?.status?.conditions || []).find(c => c.type === type);
const podReady = pod => pod?.status?.phase === 'Running' && (pod.status.conditions || []).some(c => c.type === 'Ready' && c.status === 'True');

// The workload a pod belongs to: a Deployment through its ReplicaSet (named <deployment>-<pod-template-hash>), else its owner.
export function workloadOf(pod) {
  const owner = (pod?.metadata?.ownerReferences || []).find(ref => ref.controller) || (pod?.metadata?.ownerReferences || [])[0];
  if (!owner) return null;
  const hash = pod.metadata.labels?.['pod-template-hash'];
  if (owner.kind === 'ReplicaSet' && hash && owner.name.endsWith(`-${hash}`)) return { kind: 'Deployment', name: owner.name.slice(0, -hash.length - 1), namespace: pod.metadata.namespace };
  // Without the label (or with one that does not match), a Deployment's ReplicaSet is still named
  // <deployment>-<hash of 6 to 10 characters, with a digit>.
  const named = owner.kind === 'ReplicaSet' ? owner.name.match(/^(.+)-(?=[a-z0-9]*\d)[a-z0-9]{6,10}$/) : null;
  if (named) return { kind: 'Deployment', name: named[1], namespace: pod.metadata.namespace };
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

// When the pods of a node that is down go, from their own tolerations: one sentence when they share a
// timing (the usual case), else when the first and the last are due.
const NODE_WORDS = { subject: 'Its pods', controllers: 'their controllers create' };
function evictionOf(node, pods, now) {
  const here = pods.filter(pod => pod.spec?.nodeName === node?.metadata?.name && !['Succeeded', 'Failed'].includes(pod.status?.phase));
  if (!here.length) return evictionText(evictionTiming({}, node, now), NODE_WORDS);
  const timings = here.map(pod => evictionTiming(pod, node, now));
  if (timings.every(t => t.seconds === timings[0].seconds)) return evictionText(timings[0], NODE_WORDS);
  const limited = timings.filter(t => t.left !== null).sort((a, b) => a.left - b.left);
  if (!limited.length) return evictionText(timings[0], NODE_WORDS);
  const [first, last] = [limited[0], limited[limited.length - 1]];
  const when = t => (t.left > 0 ? `in about ${elapsedText(t.left)}` : `${elapsedText(-t.left)} ago`);
  const unlimited = timings.length - limited.length;
  return `Its pods tolerate it for different times: the first ${first.left > 0 ? 'are' : 'were'} due to be evicted ${when(first)}, the last ${last.left > 0 ? 'are' : 'were'} due ${when(last)}${unlimited ? `; ${unlimited} tolerate${unlimited === 1 ? 's' : ''} it with no time limit and stay${unlimited === 1 ? 's' : ''}` : ''}.${last.left <= 0 && first.unreachable ? ' A node that cannot report cannot confirm the deletion: evicted pods stay listed as Terminating until the node returns or they are force-deleted.' : ''}`;
}

export function diagnoseNode(node, { pods = [], now = Date.now() } = {}) {
  const findings = [];
  const name = node?.metadata?.name;
  const ready = condition(node, 'Ready');
  if (!ready || ready.status === 'Unknown') {
    findings.push({ tone: 'bad', code: 'node-unreachable', title: 'The kubelet stopped reporting', text: `${ready?.message || 'The node reports no Ready condition.'}${ready?.lastTransitionTime ? ` (${since(ready.lastTransitionTime, now)} ago)` : ''}`, hints: [`The node is down, cut off from the control plane, or its kubelet stopped. ${evictionOf(node, pods, now)}`], actions: ['events'] });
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

const quoted = list => list.map(x => `\`${x}\``).join(', ');
const matches = (selector, labels = {}) => Object.entries(selector || {}).every(([k, v]) => labels[k] === v);
const selectorText = selector => Object.entries(selector || {}).map(([k, v]) => `${k}=${v}`).join(', ');

// A Service with no ready endpoints: a selector that matches nothing (and the closest labels in the
// namespace), pods that match but are not ready, or a named targetPort no matching pod declares.
export function diagnoseService(svc, { pods = [] } = {}) {
  const selector = svc?.spec?.selector;
  if (!selector || !Object.keys(selector).length || svc.spec.type === 'ExternalName') return [];
  const live = pods.filter(p => p.metadata?.namespace === svc.metadata?.namespace && !['Succeeded', 'Failed'].includes(p.status?.phase) && !p.metadata?.deletionTimestamp);
  const matching = live.filter(p => matches(selector, p.metadata?.labels));
  if (!matching.length) {
    // The pods that come closest: most selector pairs right, and what they have instead.
    let best = 0; const near = new Map();
    for (const p of live) {
      const labels = p.metadata?.labels || {};
      const right = Object.entries(selector).filter(([k, v]) => labels[k] === v).length;
      if (!right) continue;
      const diff = Object.keys(selector).filter(k => labels[k] !== selector[k]).map(k => (k in labels ? `${k}=${labels[k]}` : `no ${k} label`)).join(', ');
      if (right > best) { best = right; near.clear(); }
      if (right === best) near.set(diff, (near.get(diff) || 0) + 1);
    }
    const hint = near.size ? `Closest in this namespace: ${[...near].slice(0, 3).map(([diff, n]) => `${n} pod${n === 1 ? '' : 's'} with ${diff}`).join('; ')}. Fix the selector or the pods' labels.` : 'No pod in this namespace carries any of these labels: check the selector, the namespace, or whether the workload exists.';
    return [{ tone: 'bad', code: 'svc-no-match', title: 'The selector matches no pod', text: `Selector ${selectorText(selector)}: no pod in ${svc.metadata.namespace} has all of these labels, so the Service has no endpoints and traffic to it fails.`, hints: [hint], actions: ['yaml'] }];
  }
  const findings = [];
  const ready = matching.filter(podReady);
  if (!ready.length) findings.push({ tone: 'bad', code: 'svc-not-ready', title: 'No matching pod is ready', text: `${matching.length} pod${matching.length === 1 ? ' matches' : 's match'} the selector, but none is ready, so the Service has no endpoints: ${quoted(matching.slice(0, 5).map(p => p.metadata.name))}${matching.length > 5 ? ' …' : ''}.`, hints: ['Open one of them: its Diagnosis says why it is not ready.'], actions: [], open: { resource: 'pods', item: matching[0], label: `Open pod ${matching[0].metadata.name}` } });
  for (const port of svc.spec.ports || []) {
    if (typeof port.targetPort !== 'string' || /^\d+$/.test(port.targetPort)) continue;
    const declared = matching.some(p => (p.spec?.containers || []).some(c => (c.ports || []).some(cp => cp.name === port.targetPort)));
    if (!declared) findings.push({ tone: 'bad', code: 'svc-port-name', title: 'Its target port does not exist', text: `Port ${port.name || port.port} sends to the port named \`${port.targetPort}\`, and no matching pod declares a container port with that name, so this port has no endpoints.`, hints: ['Name the container port that way, or point targetPort at the container port\'s name or number.'], actions: ['yaml'] });
  }
  return findings;
}

// An Ingress whose backend Service or port does not exist, or whose TLS Secret is missing or expiring.
export function diagnoseIngress(ing, { services = [], secrets = [], now = Date.now() } = {}) {
  const ns = ing?.metadata?.namespace;
  const findings = [];
  const backends = [];
  if (ing?.spec?.defaultBackend?.service) backends.push({ where: 'default backend', service: ing.spec.defaultBackend.service });
  for (const rule of ing?.spec?.rules || []) for (const path of rule.http?.paths || []) if (path.backend?.service) backends.push({ where: `${rule.host || '*'}${path.path || '/'}`, service: path.backend.service });
  const seen = new Set();
  for (const { where, service } of backends) {
    const key = `${service.name}|${service.port?.number ?? service.port?.name}`;
    if (seen.has(key)) continue; seen.add(key);
    const svc = services.find(s => s.metadata?.namespace === ns && s.metadata?.name === service.name);
    if (!svc) { findings.push({ tone: 'bad', code: 'ing-no-service', title: 'Its backend Service does not exist', text: `${where} sends to Service \`${service.name}\`, which is not in ${ns}: requests there get an error from the ingress controller.`, hints: ['Create the Service, or fix the name in the Ingress.'], actions: ['yaml'] }); continue; }
    const port = service.port || {};
    const ok = (svc.spec?.ports || []).some(p => (port.number !== undefined ? p.port === port.number : p.name === port.name));
    if (!ok) findings.push({ tone: 'bad', code: 'ing-no-port', title: 'Its backend port does not exist', text: `${where} sends to port ${port.number ?? `\`${port.name}\``} of Service \`${service.name}\`, which has ${(svc.spec?.ports || []).map(p => `${p.port}${p.name ? ` (${p.name})` : ''}`).join(', ') || 'no ports'}.`, hints: ['Use one of the Service\'s ports.'], actions: ['yaml'], open: { resource: 'services', item: svc, label: `Open Service ${service.name}` } });
  }
  for (const tls of ing?.spec?.tls || []) {
    if (!tls.secretName) continue;
    const secret = secrets.find(s => s.metadata?.namespace === ns && s.metadata?.name === tls.secretName);
    if (!secret) { findings.push({ tone: 'bad', code: 'ing-no-secret', title: 'Its TLS Secret does not exist', text: `${(tls.hosts || []).join(', ') || 'TLS'} uses Secret \`${tls.secretName}\`, which is not in ${ns}: the controller serves its default certificate instead.`, hints: ['Create the Secret (or the cert-manager Certificate that writes it), or fix the name.'], actions: ['yaml'] }); continue; }
    const at = time(secret.tlsCertificate?.notAfter);
    if (Number.isFinite(at) && at - now <= 14 * 86_400_000) {
      const days = Math.floor(Math.abs(at - now) / 86_400_000);
      findings.push({ tone: at - now <= 3 * 86_400_000 ? 'bad' : 'warn', code: 'ing-cert', title: at < now ? 'Its certificate has expired' : 'Its certificate expires soon', text: `Secret \`${tls.secretName}\` for ${(tls.hosts || []).join(', ') || 'TLS'}: ${at < now ? `expired ${days} day${days === 1 ? '' : 's'} ago` : `expires in ${days} day${days === 1 ? '' : 's'}`}.`, hints: ['Renew the certificate (or check why cert-manager has not).'], actions: [], open: { resource: 'secrets', item: secret, label: `Open Secret ${tls.secretName}` } });
    }
  }
  return findings;
}

const DEFAULT_CLASS = ['storageclass.kubernetes.io/is-default-class', 'storageclass.beta.kubernetes.io/is-default-class'];
export const defaultStorageClass = classes => (classes || []).find(c => DEFAULT_CLASS.some(a => c.metadata?.annotations?.[a] === 'true')) || null;
export const claimInUse = (pvc, pods) => (pods || []).some(p => p.metadata?.namespace === pvc.metadata?.namespace && !['Succeeded', 'Failed'].includes(p.status?.phase) && (p.spec?.volumes || []).some(v => v.persistentVolumeClaim?.claimName === pvc.metadata?.name));

// The claims that pods which have not finished use, as "namespace/name": one pass over the pods, for
// a caller that asks about many claims (Problems), where claimInUse would go through every pod each time.
export function claimsInUse(pods) {
  const out = new Set();
  for (const p of pods || []) {
    if (['Succeeded', 'Failed'].includes(p.status?.phase)) continue;
    for (const v of p.spec?.volumes || []) if (v.persistentVolumeClaim?.claimName) out.add(`${p.metadata?.namespace}/${v.persistentVolumeClaim.claimName}`);
  }
  return out;
}

// Is this Pending claim simply waiting for its first pod (WaitForFirstConsumer)? That is normal.
// inUse, when given, is claimsInUse(pods), so the pods are not read again for every claim.
export function waitsForFirstConsumer(pvc, classes, pods, inUse = null) {
  const name = pvc?.spec?.storageClassName ?? defaultStorageClass(classes)?.metadata?.name;
  const cls = (classes || []).find(c => c.metadata?.name === name);
  if (cls?.volumeBindingMode !== 'WaitForFirstConsumer') return false;
  return !(inUse ? inUse.has(`${pvc.metadata?.namespace}/${pvc.metadata?.name}`) : claimInUse(pvc, pods));
}

// A claim that stays Pending: no default StorageClass, one that does not exist, a provisioner that
// failed or has not answered, or (not a problem) a class that binds only once a pod uses the claim.
export function diagnosePendingClaim(pvc, { storageClasses = [], events = [], pods = [], now = Date.now() } = {}) {
  if (pvc?.status?.phase !== 'Pending' || pvc.metadata?.deletionTimestamp) return [];
  const newest = reason => events.filter(e => e.reason === reason).sort((a, b) => time(b.lastTimestamp || b.eventTime) - time(a.lastTimestamp || a.eventTime))[0];
  // The controller reports a missing class as ProvisioningFailed too ('storageclass … "x" not found'):
  // the class check below says it better, so that event is not repeated as a generic failure.
  const failedEvent = newest('ProvisioningFailed');
  const failed = failedEvent && !/storageclass[\w.]* "[^"]+" not found/i.test(failedEvent.message || '') ? failedEvent : null;
  const findings = [];
  if (failed) findings.push({ tone: 'bad', code: 'pvc-provisioning-failed', title: 'The volume could not be created', text: failed.message || 'ProvisioningFailed', hints: ['The provisioner\'s message says why: a quota, a parameter of the StorageClass, or a zone without capacity are common.'], actions: ['events'] });
  const asked = pvc.spec?.storageClassName;
  if (asked === '') {
    findings.push({ tone: 'warn', code: 'pvc-static', title: 'Waiting for a matching PersistentVolume', text: 'storageClassName is empty, so nothing creates a volume for it: it binds only to a PersistentVolume created by hand that matches its size and access modes.', hints: ['Create such a PersistentVolume, or set a StorageClass.'], actions: ['yaml'] });
    return findings;
  }
  const cls = asked === undefined || asked === null ? defaultStorageClass(storageClasses) : storageClasses.find(c => c.metadata?.name === asked);
  if (!cls) {
    findings.push(asked ? { tone: 'bad', code: 'pvc-no-class', title: 'Its StorageClass does not exist', text: `It asks for StorageClass \`${asked}\`, which this cluster does not have${storageClasses.length ? ` (it has ${quoted(storageClasses.map(c => c.metadata.name))})` : ''}.`, hints: ['Use an existing StorageClass; the claim\'s class cannot be changed later, so recreate it.'], actions: ['yaml'] }
      : { tone: 'bad', code: 'pvc-no-default', title: 'No default StorageClass', text: 'The claim names no StorageClass and the cluster has no default one, so nothing creates its volume.', hints: [storageClasses.length ? `Mark one as default (annotation storageclass.kubernetes.io/is-default-class: "true"), or name one of ${quoted(storageClasses.map(c => c.metadata.name))} in the claim.` : 'The cluster has no StorageClass at all: install a CSI driver and its StorageClass, or create PersistentVolumes by hand.'], actions: ['yaml'] });
    return findings;
  }
  if (cls.volumeBindingMode === 'WaitForFirstConsumer' && !claimInUse(pvc, pods)) {
    findings.push({ tone: 'warn', code: 'pvc-first-consumer', title: 'Waiting for its first pod (this is normal)', text: `StorageClass \`${cls.metadata.name}\` creates the volume only once a pod uses the claim (WaitForFirstConsumer), so it can be placed in that pod's zone. No pod uses it yet.`, hints: ['Nothing to fix: it binds when a pod mounts it.'], actions: [] });
    return findings;
  }
  const waiting = newest('ExternalProvisioning');
  if (!failed && waiting) {
    const driver = (waiting.message || '').match(/external provisioner ["']([^"']+)["']/)?.[1] || cls.provisioner;
    const age = now - time(pvc.metadata?.creationTimestamp);
    findings.push({ tone: age > 5 * 60_000 ? 'bad' : 'warn', code: 'pvc-provisioner', title: `Waiting for the provisioner${driver ? ` ${driver}` : ''}`, text: waiting.message, hints: [age > 5 * 60_000 ? `It has waited ${since(pvc.metadata.creationTimestamp, now)}: check that the ${driver || 'CSI'} driver's controller pods are running and their logs.` : 'A volume usually takes seconds to a minute.'], actions: ['events'] });
  }
  return findings;
}

// Why an autoscaler does not scale: its target is missing, it cannot read metrics (and why), or it
// is pinned at its maximum. From status.conditions, with its events as a fallback.
export function hpaMetricHint(message = '') {
  const request = message.match(/missing request for (\w+)(?: in container (\S+))?/);
  if (request) return `Set a ${request[1]} request${request[2] ? ` on container \`${request[2]}\`` : ''}: utilization is measured as a share of the request.`;
  if (/could not find the requested resource \(get pods\.metrics\.k8s\.io\)|metrics\.k8s\.io.*(not found|unavailable)|the server is currently unable to handle the request/i.test(message)) return 'The resource metrics API (metrics-server) is not installed or not serving.';
  if (/no metrics returned from resource metrics API|did not receive metrics for targeted pods/i.test(message)) return 'metrics-server has no samples for its pods yet: they may have just started, or metrics-server cannot reach their nodes.';
  if (/external metric|custom metric|custom\.metrics\.k8s\.io|external\.metrics\.k8s\.io/i.test(message)) return 'The custom or external metrics adapter does not serve this metric: check the adapter and the metric name.';
  return 'The message says which metric failed and why.';
}

// Kubernetes switches an autoscaler off while its target is scaled to zero, and says so in the condition
// that otherwise reports metrics that cannot be read. Its other conditions stay as they were.
export const autoscalingOff = hpa => { const active = condition(hpa, 'ScalingActive'); return active?.status === 'False' && active.reason === 'ScalingDisabled'; };

export function diagnoseHPA(hpa, { events = [] } = {}) {
  const findings = [];
  const target = hpa?.spec?.scaleTargetRef || {};
  const able = condition(hpa, 'AbleToScale'); const active = condition(hpa, 'ScalingActive'); const limited = condition(hpa, 'ScalingLimited');
  if (able?.status === 'False') {
    const missing = /not found/i.test(able.message || '');
    findings.push({ tone: 'bad', code: missing ? 'hpa-no-target' : 'hpa-cannot-scale', title: missing ? 'Its target does not exist' : 'It cannot change the replica count', text: able.message || able.reason, hints: [missing ? `${target.kind || 'The target'} \`${target.name}\` is not in this namespace: create it, or fix scaleTargetRef.` : 'The controller could not read or update the target\'s scale; the message says why.'], actions: ['events', 'yaml'] });
  }
  if (autoscalingOff(hpa)) return findings;
  const metricEvent = events.filter(e => /^FailedGet(Resource|External|Object|Pods)Metric$|^FailedComputeMetricsReplicas$/.test(e.reason || '')).sort((a, b) => time(b.lastTimestamp || b.eventTime) - time(a.lastTimestamp || a.eventTime))[0];
  if (active?.status === 'False' && able?.status !== 'False') {
    const message = active.message || metricEvent?.message || active.reason;
    findings.push({ tone: 'bad', code: 'hpa-no-metrics', title: 'It cannot read its metrics', text: message, hints: [hpaMetricHint(message)], actions: ['events', 'yaml'] });
  } else if (!active && metricEvent) {
    findings.push({ tone: 'bad', code: 'hpa-no-metrics', title: 'It cannot read its metrics', text: metricEvent.message, hints: [hpaMetricHint(metricEvent.message)], actions: ['events'] });
  }
  if (limited?.status === 'True' && limited.reason === 'TooManyReplicas') findings.push({ tone: 'warn', code: 'hpa-at-max', title: `Pinned at its maximum (${hpa.spec?.maxReplicas} replicas)`, text: limited.message || 'the desired replica count is more than the maximum replica count', hints: ['It would add replicas if it could: raise maxReplicas, or find out why load is this high.'], actions: ['events', 'yaml'] });
  return findings;
}
