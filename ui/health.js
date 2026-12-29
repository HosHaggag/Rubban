// Health of one list row, in a word and a tone ('good' | 'warn' | 'bad' | ''), so every list can
// tint the rows that need attention and offer "Healthy · Warning · Failing" filters. Pure: no DOM.
import { certExpiry } from './certs-core.js';
import { nodeTroubles } from './kinds-core.js';
import { statusTone } from './status.js';

const WAITING_BAD = /BackOff|Err|Error|OOMKilled|Invalid|CreateContainerConfigError|DeadlineExceeded/;

function podTone(item) {
  if (item.metadata?.deletionTimestamp) return 'warn';
  const containers = [...(item.status?.initContainerStatuses || []), ...(item.status?.containerStatuses || [])];
  const reason = containers.map(c => c.state?.waiting?.reason || (c.state?.terminated && c.state.terminated.exitCode !== 0 ? c.state.terminated.reason || 'Error' : '')).find(value => value && !['ContainerCreating', 'PodInitializing'].includes(value));
  if (reason) return WAITING_BAD.test(reason) ? 'bad' : 'warn';
  const phase = item.status?.phase;
  if (phase === 'Failed' || phase === 'Unknown') return 'bad';
  if (phase === 'Pending') return 'warn';
  if (phase === 'Running' && containers.length && containers.some(c => !c.ready)) return 'warn';
  return phase === 'Running' || phase === 'Succeeded' ? 'good' : '';
}

// Desired, ready and updated replicas of a workload (DaemonSets count scheduled nodes).
export function replicaCounts(resource, item) {
  const status = item.status || {};
  if (resource === 'daemonsets') return { desired: status.desiredNumberScheduled ?? 0, ready: status.numberReady ?? 0, updated: status.updatedNumberScheduled ?? 0, available: status.numberAvailable ?? 0 };
  return { desired: item.spec?.replicas ?? 1, ready: status.readyReplicas ?? 0, updated: status.updatedReplicas ?? 0, available: status.availableReplicas ?? 0 };
}

// A workload's state in plain words: Healthy, Rolling out, Degraded, Unavailable, Scaled to zero, Paused.
export function workloadState(resource, item) {
  const { desired, ready, updated } = replicaCounts(resource, item);
  const conditions = item.status?.conditions || [];
  const progressing = conditions.find(c => c.type === 'Progressing');
  const failure = conditions.find(c => c.type === 'ReplicaFailure' && c.status === 'True');
  if (item.metadata?.deletionTimestamp) return { label: 'Terminating', tone: 'warn' };
  if (item.spec?.paused) return { label: 'Paused', tone: 'warn', detail: `${ready}/${desired} ready` };
  if (desired === 0) return { label: 'Scaled to zero', tone: '', detail: 'no replicas requested' };
  if (progressing?.reason === 'ProgressDeadlineExceeded') return { label: 'Rollout stuck', tone: 'bad', detail: progressing.message || `${ready}/${desired} ready` };
  if (failure) return { label: 'Failing', tone: 'bad', detail: failure.message || failure.reason };
  if (ready === 0) return { label: 'Unavailable', tone: 'bad', detail: `0/${desired} ready` };
  const generation = item.metadata?.generation; const observed = item.status?.observedGeneration;
  const rolling = (generation && observed && observed < generation) || (updated < desired && resource !== 'replicasets');
  if (ready < desired) return { label: rolling ? 'Rolling out' : 'Degraded', tone: 'warn', detail: `${ready}/${desired} ready` };
  if (rolling) return { label: 'Rolling out', tone: 'warn', detail: `${updated}/${desired} updated` };
  return { label: 'Healthy', tone: 'good', detail: `${ready}/${desired} ready` };
}

const WORKLOADS = new Set(['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'replicationcontrollers']);

// `fill`: for a volume claim, how full it is ('critical', 'warning' or ''; volumes-core.js), so a
// claim that Problems calls almost full is not a green row in the list.
export function healthTone(resource, item, { fill = '' } = {}) {
  if (!item || typeof item !== 'object') return '';
  if (resource === 'pods') return podTone(item);
  if (WORKLOADS.has(resource)) {
    // Old ReplicaSets of a Deployment sit at zero replicas: not a problem.
    if (resource === 'replicasets' && (item.spec?.replicas ?? 1) === 0) return '';
    return workloadState(resource, item).tone;
  }
  if (resource === 'jobs') {
    const conditions = item.status?.conditions || [];
    if (conditions.some(c => c.type === 'Failed' && c.status === 'True')) return 'bad';
    if (conditions.some(c => c.type === 'Complete' && c.status === 'True')) return 'good';
    return (item.status?.failed || 0) > 0 ? 'warn' : '';
  }
  if (resource === 'nodes') {
    if ((item.status?.conditions || []).find(c => c.type === 'Ready')?.status !== 'True') return 'bad';
    return item.spec?.unschedulable || nodeTroubles(item).length ? 'warn' : 'good';
  }
  if (resource === 'persistentvolumeclaims') {
    if (item.status?.phase === 'Lost' || fill === 'critical') return 'bad';
    if (item.metadata?.deletionTimestamp || fill === 'warning' || item.status?.phase !== 'Bound') return 'warn';
    return 'good';
  }
  if (resource === 'events') return item.type === 'Warning' ? 'warn' : '';
  // A TLS Secret whose certificate Problems lists (expired or close to it) gets the same edge.
  if (resource === 'secrets') { const level = certExpiry(item.tlsCertificate?.notAfter)?.level; return level === 'critical' ? 'bad' : level === 'warning' ? 'warn' : ''; }
  if (resource === 'applications.argoproj.io') {
    const health = item.status?.health?.status; const sync = item.status?.sync?.status;
    if (['Degraded', 'Missing'].includes(health)) return 'bad';
    if (health === 'Progressing' || health === 'Suspended' || sync === 'OutOfSync') return 'warn';
    return health === 'Healthy' ? 'good' : '';
  }
  // The kinds of an operator (their names have a dot): what their status says, when that is known.
  return resource.includes('.') ? statusTone(item) : '';
}

const FACET_KINDS = new Set(['pods', 'jobs', 'nodes', 'persistentvolumeclaims', 'applications.argoproj.io', ...WORKLOADS]);
// Filter chips for a list: only for kinds whose health we can tell.
// `toneOf`: the list's own tone for an item when it knows more than the object (volume fill); then
// tones are not cached by object, since that knowledge changes without the object changing.
export function healthFacets(resource, toneFor = null) {
  if (!FACET_KINDS.has(resource)) return null;
  // Argo CD's own words: its Degraded is the red group, so "Degraded 0 · Failing 2" put a Degraded
  // application under Failing.
  const words = resource === 'pods' ? ['Running', 'Pending / not ready', 'Failing'] : resource === 'nodes' ? ['Ready', 'Pressure / cordoned', 'Not ready'] : resource === 'applications.argoproj.io' ? ['Healthy', 'Progressing / out of sync', 'Degraded / missing'] : ['Healthy', 'Degraded', 'Failing'];
  // A live list hands the same objects back on every batch until they change, so an item's tone is
  // remembered by the object: counting the chips of 10,000 pods then costs one lookup each.
  const tones = new WeakMap();
  const toneOf = toneFor || (item => { let tone = tones.get(item); if (tone === undefined) { tone = healthTone(resource, item); tones.set(item, tone); } return tone; });
  const facets = [
    { id: 'good', label: words[0], tone: 'good', test: item => toneOf(item) === 'good' },
    { id: 'warn', label: words[1], tone: 'warn', test: item => toneOf(item) === 'warn' },
    { id: 'bad', label: words[2], tone: 'bad', test: item => toneOf(item) === 'bad' },
  ];
  facets.classify = toneOf;
  return facets;
}
