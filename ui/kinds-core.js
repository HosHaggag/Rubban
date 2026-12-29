// Pure helpers behind the per-kind columns (kinds.js): kind and resource names, owners, container
// and node states, autoscaler metrics. No DOM, so they have node --test tests (kinds-core.test.mjs).
export const CORE_KINDS = {
  Pod: 'pods', Deployment: 'deployments', DaemonSet: 'daemonsets', StatefulSet: 'statefulsets', ReplicaSet: 'replicasets', ReplicationController: 'replicationcontrollers',
  Job: 'jobs', CronJob: 'cronjobs', Node: 'nodes', Namespace: 'namespaces', Service: 'services', Endpoints: 'endpoints', EndpointSlice: 'endpointslices', Ingress: 'ingresses',
  IngressClass: 'ingressclasses', NetworkPolicy: 'networkpolicies', ConfigMap: 'configmaps', Secret: 'secrets', ResourceQuota: 'resourcequotas', LimitRange: 'limitranges',
  HorizontalPodAutoscaler: 'horizontalpodautoscalers', PodDisruptionBudget: 'poddisruptionbudgets', PriorityClass: 'priorityclasses', RuntimeClass: 'runtimeclasses', Lease: 'leases',
  MutatingWebhookConfiguration: 'mutatingwebhookconfigurations', ValidatingWebhookConfiguration: 'validatingwebhookconfigurations', PersistentVolumeClaim: 'persistentvolumeclaims',
  PersistentVolume: 'persistentvolumes', StorageClass: 'storageclasses', ServiceAccount: 'serviceaccounts', Role: 'roles', ClusterRole: 'clusterroles', RoleBinding: 'rolebindings',
  ClusterRoleBinding: 'clusterrolebindings', CustomResourceDefinition: 'customresourcedefinitions', Event: 'events', ControllerRevision: 'controllerrevisions',
  VerticalPodAutoscaler: 'verticalpodautoscalers.autoscaling.k8s.io',
};
// The plural (with .group for non-core kinds) a kind is served under, from the cluster's discovery.
export function resourceForKindIn(discovery, kind, apiVersion = '') {
  const group = apiVersion.includes('/') ? apiVersion.split('/')[0] : '';
  const builtin = !group || ['apps', 'batch', 'autoscaling', 'policy', 'networking.k8s.io', 'rbac.authorization.k8s.io', 'storage.k8s.io', 'apiextensions.k8s.io', 'admissionregistration.k8s.io', 'scheduling.k8s.io', 'node.k8s.io', 'coordination.k8s.io', 'discovery.k8s.io', 'events.k8s.io'].includes(group);
  if (builtin && CORE_KINDS[kind]) return CORE_KINDS[kind];
  const found = (discovery || []).find(resource => resource.kind === kind && (!group || resource.group === group));
  if (found) return found.group ? `${found.name}.${found.group}` : found.name;
  if (CORE_KINDS[kind]) return CORE_KINDS[kind];
  return `${kind.toLowerCase()}s${group ? `.${group}` : ''}`;
}
export const kindOf = resource => Object.entries(CORE_KINDS).find(([, value]) => value === resource)?.[0] || '';
export const controllerOf = item => (item.metadata?.ownerReferences || []).find(ref => ref.controller) || (item.metadata?.ownerReferences || [])[0] || null;
export const podRestarts = item => (item.status?.containerStatuses || []).reduce((sum, c) => sum + (c.restartCount || 0), 0);
export const podReady = item => { const statuses = item.status?.containerStatuses || []; return `${statuses.filter(c => c.ready).length}/${item.spec?.containers?.length || statuses.length || 0}`; };
export const nodeRoles = item => { const roles = Object.keys(item.metadata?.labels || {}).filter(key => key.startsWith('node-role.kubernetes.io/')).map(key => key.slice('node-role.kubernetes.io/'.length) || 'node'); const legacy = item.metadata?.labels?.['kubernetes.io/role']; if (legacy && !roles.includes(legacy)) roles.push(legacy); return roles; };
export const isControlPlane = item => nodeRoles(item).some(role => ['control-plane', 'master'].includes(role));
const metricKey = metric => { const type = metric?.type || ''; const body = metric?.[type.charAt(0).toLowerCase() + type.slice(1)] || {}; return `${type}:${body.name || body.metric?.name || ''}`; };
export function containerState(status) {
  if (!status) return ['pending', 'Pending'];
  if (status.state?.running) return status.ready === false ? ['warn', 'Running, not ready'] : ['good', 'Running'];
  if (status.state?.waiting) return [/BackOff|Err|Invalid/.test(status.state.waiting.reason || '') ? 'bad' : 'warn', status.state.waiting.reason || 'Waiting'];
  if (status.state?.terminated) return [status.state.terminated.exitCode === 0 ? 'done' : 'bad', `${status.state.terminated.reason || 'Terminated'} (exit ${status.state.terminated.exitCode})`];
  return ['pending', 'Unknown'];
}
// The conditions a healthy node has as True: Ready, the like that EKS' node monitoring agent adds
// (KernelReady, StorageReady, …), and EtcdIsVoter of a k3s or RKE2 server. Any other one that is True is
// trouble: the kubelet's pressures, NetworkUnavailable and what node-problem-detector reports.
export const trueWhenHealthy = type => /Ready$|^EtcdIsVoter$/.test(type);
export const nodeTroubles = item => (item?.status?.conditions || []).filter(c => c.status === 'True' && !trueWhenHealthy(c.type)).map(c => c.type);
export function nodeCondition(item) {
  if (!item.status?.conditions) return ['Unknown', 'warn'];
  const ready = item.status.conditions.find(c => c.type === 'Ready');
  // Ready=Unknown is a node whose kubelet stopped reporting: kubectl prints "Unknown", which reads as
  // "Rubban does not know"; say that it is not ready and why.
  const parts = [ready?.status === 'True' ? 'Ready' : ready?.status === 'Unknown' ? 'NotReady · no heartbeat' : 'NotReady'];
  if (item.spec?.unschedulable) parts.push('SchedulingDisabled');
  parts.push(...nodeTroubles(item));
  return [parts.join(', '), ready?.status !== 'True' ? 'bad' : parts.length > 1 ? 'warn' : 'good'];
}
// The events of an object: how to ask the cluster for them, and which of the answer are its own. The
// kubelet writes a node's name where other components write its uid, so a node is asked for by name.
export function eventsOf(item, name = item.metadata?.name) {
  const uid = item.metadata?.uid; const node = item.kind === 'Node';
  return { fieldSelector: node ? `involvedObject.kind=Node,involvedObject.name=${name}` : uid ? `involvedObject.uid=${uid}` : undefined,
    has: event => { const target = event.involvedObject || event.regarding || {}; return uid && target.uid ? target.uid === uid || (node && target.kind === 'Node' && target.uid === name) : target.name === name; } };
}
// A Job's status in a word and a tone, the same in its list and its details.
export function jobStatus(item) {
  const is = type => (item.status?.conditions || []).some(c => c.type === type && c.status === 'True');
  if (is('Complete')) return ['Complete', 'good'];
  if (is('Failed')) return ['Failed', 'bad'];
  if (item.spec?.suspend) return ['Suspended', 'warn'];
  return item.status?.active ? ['Running', 'info'] : ['Pending', 'warn'];
}
// Condition types that are a problem when True (MemoryPressure, LowConfidence, …); the others are one when False.
export const badWhenTrue = type => /Pressure|Unavailable|Failed|Stalled|ReplicaFailure|ScalingLimited|LowConfidence|NoPodsMatched|Degraded|Terminating/.test(type);
const LACKING = { ScalingActive: 'Not scaling', AbleToScale: 'Cannot scale', RecommendationProvided: 'No recommendation' };
const TROUBLE = { ScalingLimited: ['At its maximum', 'warn'], LowConfidence: ['Low confidence', 'warn'], NoPodsMatched: ['No pods matched', 'bad'] };
function conditionMark({ type, status, reason }) {
  if (status === 'Unknown') return [reason || `${type} unknown`, 'warn'];
  if (badWhenTrue(type)) {
    // An autoscaler held at its minimum has little to do; only one held at its maximum lacks something.
    if (status !== 'True' || (type === 'ScalingLimited' && reason !== 'TooManyReplicas')) return null;
    return TROUBLE[type] || [type, 'bad'];
  }
  if (status === 'True') return [type, type === 'Progressing' ? 'info' : 'good'];
  // Not a fault: a target scaled to zero turns its autoscaler off, and a VPA has read its history.
  if (type === 'ScalingActive' && reason === 'ScalingDisabled') return ['Scaling off', ''];
  if (type === 'FetchingHistory') return null;
  return [LACKING[type] || `Not ${type.toLowerCase()}`, type === 'RecommendationProvided' ? 'warn' : 'bad'];
}
// The conditions of these types as [words, tone] for a list's cell, what is wrong first.
export function conditionMarks(item, types) {
  const marks = (item.status?.conditions || []).filter(condition => types.includes(condition.type)).map(conditionMark).filter(Boolean);
  const rank = ([, tone]) => ({ bad: 0, warn: 1 })[tone] ?? 2;
  return marks.filter(([text], index) => marks.findIndex(mark => mark[0] === text) === index).sort((a, b) => rank(a) - rank(b));
}
export function hpaMetric(metric, current) {
  const type = metric.type;
  const spec = metric[type.charAt(0).toLowerCase() + type.slice(1)] || {};
  const name = spec.name || spec.metric?.name || spec.resource?.name || type;
  const target = spec.target || {};
  const currentSpec = current?.[type.charAt(0).toLowerCase() + type.slice(1)]?.current || {};
  const targetText = target.averageUtilization !== undefined ? `${target.averageUtilization}%` : target.averageValue || target.value || '—';
  const currentText = currentSpec.averageUtilization !== undefined ? `${currentSpec.averageUtilization}%` : currentSpec.averageValue || currentSpec.value || 'unknown';
  return { name, type, target: targetText, current: currentText };
}
export function hpaMetrics(item) {
  const specs = item.spec?.metrics || (item.spec?.targetCPUUtilizationPercentage !== undefined ? [{ type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: item.spec.targetCPUUtilizationPercentage } } }] : []);
  const currents = item.status?.currentMetrics || (item.status?.currentCPUUtilizationPercentage !== undefined ? [{ type: 'Resource', resource: { name: 'cpu', current: { averageUtilization: item.status.currentCPUUtilizationPercentage } } }] : []);
  return specs.map((metric, index) => hpaMetric(metric, currents.find(current => metricKey(current) === metricKey(metric)) || currents[index]));
}
