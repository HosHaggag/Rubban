// What is wrong in a cluster, judged from the objects the live feeds already hold. Pure: the clock and the
// "first seen" memory are passed in, so every rule can be tested with fixture objects.
//
// A problem is { id, context, resource, namespace, name, severity: 'critical'|'warning'|'info', title,
// detail, since } with id = context|resource|namespace|name|rule, stable while the problem lasts.

import { formatDuration, parseQuantity, formatCPU, formatBytes } from './format.js';
import { volumeProblem } from './volumes-core.js';
import { missedRun } from './cronjobs-core.js';
import { secretCertProblem, certificateProblem } from './certs-core.js';
import { workloadOf, autoscalingOff } from './diagnose-objects.js';
import { diagnosePod, diagnoseWorkload, failedCreateReason } from './diagnose.js';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
export const GRACE = 5 * MINUTE;
const STUCK_POD = 10 * MINUTE;
const FATAL_WAITING = new Set(['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull', 'CreateContainerConfigError', 'CreateContainerError', 'RunContainerError', 'InvalidImageName']);

const time = value => { const t = Date.parse(value); return Number.isFinite(t) ? t : NaN; };
const meta = item => item.metadata || {};
const condition = (item, type) => (item.status?.conditions || []).find(c => c.type === type);
// Titles shared with the Diagnosis and with the grouping in problems-group.js.
export const CRASH_LOOP = 'Crash loop: the container keeps exiting';
export const FEWER_REPLICAS = 'Fewer replicas than requested';

// Builds the problem record for an item.
function make(ctx, resource, item, rule, severity, title, detail = '', since = null) {
  const m = meta(item);
  const namespace = m.namespace || '';
  const record = { id: [ctx.context, resource, namespace, m.name, rule].join('|'), context: ctx.context, resource, namespace, name: m.name, severity, title, detail, since };
  // Pods carry their workload (null without an owner) so Problems groups them by it, not by name.
  if (resource === 'pods') { const w = workloadOf(item); record.workload = w ? { kind: w.kind, name: w.name } : null; }
  return record;
}
// The time a condition began, or when we first saw it when the object does not say.
const startedAt = (ctx, id, hint) => (Number.isFinite(hint) ? hint : ctx.firstSeen ? ctx.firstSeen(id) : ctx.now);

function podProblems(pod, ctx) {
  const out = [];
  if (meta(pod).deletionTimestamp) {
    // Deleted and still here: its grace period ended more than STUCK_POD ago.
    const due = time(meta(pod).deletionTimestamp);
    if (ctx.now - due > STUCK_POD) {
      const grace = meta(pod).deletionGracePeriodSeconds ?? pod.spec?.terminationGracePeriodSeconds ?? 30;
      out.push(make(ctx, 'pods', pod, 'stuck-deleting', 'warning', 'Stuck deleting', `Deleting for ${formatDuration(ctx.now - due + grace * 1000)}, grace period ${grace} s${(meta(pod).finalizers || []).length ? `; finalizers: ${meta(pod).finalizers.join(', ')}` : ''}`, meta(pod).deletionTimestamp));
    }
    return out;
  }
  const status = pod.status || {};
  const statuses = [...(status.initContainerStatuses || []), ...(status.containerStatuses || [])];
  const seen = new Set();
  for (const cs of statuses) {
    const reason = cs.state?.waiting?.reason;
    if (FATAL_WAITING.has(reason) && !seen.has(reason)) {
      seen.add(reason);
      // The row leads with the cause when the pod's own status tells it, in the Diagnosis's words; the
      // kubelet's reason follows. The id keeps the reason, so snoozes and links stay the same.
      // A crash loop with no finished run to look at says nothing more than the kubelet does.
      const known = f => f.container === cs.name && f.code !== 'not-ready' && (f.code !== 'crashloop' || Boolean(cs.lastState?.terminated || cs.state?.terminated));
      const cause = diagnosePod(pod, { now: ctx.now }).find(known);
      // A crash loop with nothing more to say still gets the Diagnosis's title; the reason leads the second line.
      const title = cause ? cause.title : reason === 'CrashLoopBackOff' ? CRASH_LOOP : reason;
      const detail = cause ? `${reason} · ${cause.text}` : `${reason === 'CrashLoopBackOff' ? `${reason} · ` : ''}${cs.name}: ${cs.state.waiting.message || reason}`;
      out.push(make(ctx, 'pods', pod, `waiting-${reason}`, 'critical', title, detail.replace(/`/g, '').slice(0, 300), cs.lastState?.terminated?.finishedAt || null));
    }
  }
  const oom = statuses.find(cs => [cs.lastState?.terminated, cs.state?.terminated].some(t => t?.reason === 'OOMKilled' && ctx.now - time(t.finishedAt) < HOUR));
  if (oom) {
    const t = [oom.state?.terminated, oom.lastState?.terminated].find(x => x?.reason === 'OOMKilled');
    out.push(make(ctx, 'pods', pod, 'oomkilled', 'warning', 'Was killed for using too much memory', `OOMKilled · ${oom.name} ran out of memory`, t.finishedAt));
  }
  const restarting = statuses.find(cs => cs.restartCount >= 5 && ctx.now - time(cs.lastState?.terminated?.finishedAt) < HOUR);
  if (restarting) out.push(make(ctx, 'pods', pod, 'restarts', 'warning', `${restarting.restartCount} restarts`, `${restarting.name} keeps restarting (${restarting.lastState.terminated.reason || 'exit ' + restarting.lastState.terminated.exitCode})`, restarting.lastState.terminated.finishedAt));
  const phase = status.phase;
  const created = time(meta(pod).creationTimestamp);
  if (phase === 'Pending' && ctx.now - created > GRACE) {
    const scheduled = condition(pod, 'PodScheduled');
    if (scheduled?.status === 'False' && scheduled.reason === 'Unschedulable') out.push(make(ctx, 'pods', pod, 'unschedulable', 'critical', 'Cannot be scheduled', `Unschedulable · ${scheduled.message || 'no node can run this pod'}`.slice(0, 300), meta(pod).creationTimestamp));
    else out.push(make(ctx, 'pods', pod, 'pending', 'warning', 'Pending', `Pending for ${formatDuration(ctx.now - created)}`, meta(pod).creationTimestamp));
  }
  const ready = condition(pod, 'Ready');
  if (phase === 'Running' && ready?.status === 'False' && ctx.now - time(ready.lastTransitionTime) > GRACE && !seen.size) {
    if (ready.reason === 'NodeNotReady') out.push(make(ctx, 'pods', pod, 'not-ready', 'warning', 'Its node is not ready', `${pod.spec?.nodeName || 'Its node'} is not ready, so its pods are marked not ready and are evicted if it does not come back`, ready.lastTransitionTime));
    else out.push(make(ctx, 'pods', pod, 'not-ready', 'warning', 'Not ready', ready.message || ready.reason || 'The pod is running but not ready', ready.lastTransitionTime));
  }
  if (status.reason === 'Evicted') out.push(make(ctx, 'pods', pod, 'evicted', 'info', 'Evicted', (status.message || '').slice(0, 300), meta(pod).creationTimestamp));
  else if (phase === 'Failed' && !(meta(pod).ownerReferences || []).some(o => o.kind === 'Job')) {
    const preempted = condition(pod, 'DisruptionTarget');
    if (preempted?.status === 'True' && preempted.reason === 'PreemptionByScheduler') out.push(make(ctx, 'pods', pod, 'failed', 'warning', 'Removed for a higher-priority pod', preempted.message || 'Preempted by the scheduler', meta(pod).creationTimestamp));
    else out.push(make(ctx, 'pods', pod, 'failed', 'warning', 'Failed', status.message || status.reason || 'The pod failed', meta(pod).creationTimestamp));
  }
  return out;
}

// A number of pods, or a percentage of them (rounded up, as Kubernetes does for these kinds); 1 when unset.
const podCount = (value, total) => (/%$/.test(String(value)) ? Math.ceil((parseInt(value, 10) / 100) * total) : Number(value ?? 1));
// Is a rolling update under way that has no more pods down than its maxUnavailable allows? A Deployment's
// conditions say so; for the others it is counted.
function rollingWithinBudget(resource, item, desired, available) {
  const status = item.status || {};
  if (resource === 'deployments') {
    const progressing = condition(item, 'Progressing');
    return condition(item, 'Available')?.status === 'True' && progressing?.status === 'True' && progressing.reason !== 'NewReplicaSetAvailable';
  }
  const rolling = resource === 'daemonsets' ? (status.updatedNumberScheduled ?? 0) < desired : Boolean(status.updateRevision) && status.currentRevision !== status.updateRevision;
  return rolling && available >= desired - podCount(item.spec?.updateStrategy?.rollingUpdate?.maxUnavailable, desired);
}

function workloadProblems(resource, item, ctx) {
  const out = [];
  const status = item.status || {};
  let desired; let available;
  if (resource === 'daemonsets') { desired = status.desiredNumberScheduled ?? 0; available = status.numberAvailable ?? status.numberReady ?? 0; }
  else { desired = item.spec?.replicas ?? 1; available = status.availableReplicas ?? status.readyReplicas ?? 0; }
  const progressing = condition(item, 'Progressing');
  if (progressing?.status === 'False' && progressing.reason === 'ProgressDeadlineExceeded') {
    out.push(make(ctx, resource, item, 'deadline', 'critical', 'Rollout stuck', progressing.message || 'ProgressDeadlineExceeded', progressing.lastUpdateTime || progressing.lastTransitionTime));
  } else if (available < desired) {
    const id = [ctx.context, resource, meta(item).namespace || '', meta(item).name, 'unavailable'].join('|');
    // A rolling update has pods down for as long as it runs. The controller of a Deployment watches that it
    // moves (one that does not is "Rollout stuck", above); for a StatefulSet or DaemonSet the five minutes
    // start again with every pod it has updated.
    const rolling = rollingWithinBudget(resource, item, desired, available);
    if (rolling && resource === 'deployments') return out;
    const availableCondition = condition(item, 'Available');
    const hint = availableCondition?.status === 'False' ? time(availableCondition.lastTransitionTime) : NaN;
    const since = startedAt(ctx, rolling ? `${id}|updated ${status.updatedReplicas ?? status.updatedNumberScheduled ?? 0}` : id, hint);
    if (ctx.now - since > GRACE) {
      // When its pods are refused (a FailedCreate event of the workload or its ReplicaSet), say by what.
      const refused = ctx.failedCreate ? diagnoseWorkload(resource, item, { events: ctx.failedCreate(resource, item) || [], now: ctx.now }).find(f => f.code === 'failed-create') : null;
      const message = refused ? (ctx.failedCreate(resource, item) || []).filter(e => e.reason === 'FailedCreate').map(e => e.message).find(m => refused.text.includes(m)) : '';
      if (refused) out.push(make(ctx, resource, item, 'unavailable', 'critical', 'Pods cannot be created', `${available}/${desired} available · ${failedCreateReason(message || refused.text)}`, new Date(since).toISOString()));
      else out.push(make(ctx, resource, item, 'unavailable', 'critical', FEWER_REPLICAS, `${available}/${desired} available`, new Date(since).toISOString()));
    }
  }
  return out;
}

function jobProblems(job, ctx) {
  const failed = condition(job, 'Failed');
  return failed?.status === 'True' ? [make(ctx, 'jobs', job, 'failed', 'warning', 'Job failed', failed.message || failed.reason || '', failed.lastTransitionTime)] : [];
}

function cronJobProblems(cronJob, ctx) {
  const missed = missedRun(cronJob, ctx.now);
  if (!missed) return [];
  return [make(ctx, 'cronjobs', cronJob, 'missed', 'warning', 'Missed its last run', `A run was due ${formatDuration(missed.late)} ago${missed.last ? `; the last one started ${formatDuration(ctx.now - missed.last.getTime())} ago` : '; it has never run'}`, missed.expected.toISOString())];
}

// What a quota resource limits, for "new … will be refused".
function quotaRefuses(key) {
  if (/^(count\/)?pods$|^(requests|limits)\.(cpu|memory|ephemeral-storage)|^(cpu|memory|ephemeral-storage)$/.test(key)) return 'pods';
  if (/storage|persistentvolumeclaims/.test(key)) return 'volume claims';
  if (/^(count\/)?services/.test(key)) return 'Services';
  const counted = key.match(/^count\/([a-z0-9-]+)/);
  return counted ? counted[1] : 'objects';
}
const quotaAmount = (key, value) => (/cpu/.test(key) ? formatCPU(value) : /memory|storage/.test(key) ? formatBytes(value) : String(Math.round(value)));
function quotaProblems(quota, ctx) {
  const hard = quota.status?.hard || quota.spec?.hard || {}; const used = quota.status?.used || {};
  const rows = Object.keys(hard).map(key => { const h = parseQuantity(hard[key]); const u = parseQuantity(used[key] ?? 0); return { key, h, u, fraction: h > 0 ? u / h : 0 }; })
    .filter(row => row.h > 0 && row.fraction >= 0.9).sort((a, b) => b.fraction - a.fraction);
  if (!rows.length) return [];
  const text = row => (row.fraction >= 1
    ? `${row.key}: ${quotaAmount(row.key, row.u)} of ${quotaAmount(row.key, row.h)} used: new ${quotaRefuses(row.key)} will be refused`
    : `${row.key}: ${Math.floor(row.fraction * 100)}% used, ${quotaAmount(row.key, row.h - row.u)} left`);
  const full = rows[0].fraction >= 1;
  return [make(ctx, 'resourcequotas', quota, 'quota', full ? 'critical' : 'warning', full ? 'Quota used up' : 'Quota almost used up', rows.map(text).join(' · ').slice(0, 400))];
}

// TLS Secrets (the feed asks for type=kubernetes.io/tls only). A Secret that a cert-manager Certificate
// writes is reported through the Certificate instead (ctx.ownedByCertificate).
function secretProblems(secret, ctx) {
  if (ctx.ownedByCertificate?.(meta(secret).namespace, meta(secret).name)) return [];
  const p = secretCertProblem(secret, ctx.now);
  return p ? [make(ctx, 'secrets', secret, 'certificate', p.severity, p.title, p.detail, secret.tlsCertificate?.notAfter || null)] : [];
}
function certificateProblems(cert, ctx) {
  const p = certificateProblem(cert, ctx.now);
  return p ? [make(ctx, 'certificates.cert-manager.io', cert, 'certificate', p.severity, p.title, p.detail, cert.status?.notAfter || null)] : [];
}

function hpaProblems(hpa, ctx) {
  const able = condition(hpa, 'AbleToScale'); const active = condition(hpa, 'ScalingActive'); const limited = condition(hpa, 'ScalingLimited');
  if (able?.status === 'False') return [make(ctx, 'horizontalpodautoscalers', hpa, 'cannot-scale', 'warning', /not found/i.test(able.message || '') ? 'Autoscaler target missing' : 'Autoscaler cannot scale', (able.message || able.reason || '').slice(0, 300), able.lastTransitionTime || null)];
  if (autoscalingOff(hpa)) return [];
  if (active?.status === 'False') return [make(ctx, 'horizontalpodautoscalers', hpa, 'no-metrics', 'warning', 'Autoscaler cannot read metrics', (active.message || active.reason || '').slice(0, 300), active.lastTransitionTime || null)];
  if (limited?.status === 'True' && limited.reason === 'TooManyReplicas') return [make(ctx, 'horizontalpodautoscalers', hpa, 'at-max', 'warning', 'Autoscaler at its maximum', `Wants more than maxReplicas (${hpa.spec?.maxReplicas})`, limited.lastTransitionTime || null)];
  return [];
}

function namespaceProblems(ns, ctx) {
  const since = time(meta(ns).deletionTimestamp);
  if (!(ctx.now - since > GRACE)) return [];
  const holding = (ns.status?.conditions || []).filter(c => c.status === 'True' && /^Namespace/.test(c.type || '')).map(c => c.message || c.reason).filter(Boolean);
  return [make(ctx, 'namespaces', ns, 'stuck-terminating', 'warning', 'Namespace stuck terminating', `Terminating for ${formatDuration(ctx.now - since)}${holding.length ? `: ${holding.join(' · ')}` : ''}`.slice(0, 400), meta(ns).deletionTimestamp)];
}

function pvcProblems(pvc, ctx) {
  if (meta(pvc).deletionTimestamp) {
    const since = time(meta(pvc).deletionTimestamp);
    if (!(ctx.now - since > GRACE)) return [];
    const finalizers = meta(pvc).finalizers || [];
    return [make(ctx, 'persistentvolumeclaims', pvc, 'stuck-deleting', 'warning', 'Claim stuck deleting', `Deleting for ${formatDuration(ctx.now - since)}${finalizers.length ? `; held by ${finalizers.join(', ')}${finalizers.includes('kubernetes.io/pvc-protection') ? ' (a pod still uses it)' : ''}` : ''}`, meta(pvc).deletionTimestamp)];
  }
  if (pvc.status?.phase === 'Bound') {
    // ctx.volume(namespace, name) is the kubelet's usage of the claim, when it could be read.
    const full = volumeProblem(ctx.volume?.(meta(pvc).namespace, meta(pvc).name));
    return full ? [make(ctx, 'persistentvolumeclaims', pvc, 'full', full.severity, full.title, full.detail)] : [];
  }
  if (pvc.status?.phase !== 'Pending' || ctx.now - time(meta(pvc).creationTimestamp) <= GRACE) return [];
  // A class that binds when the first pod uses the claim leaves it Pending until then: that is normal.
  if (ctx.waitsForFirstConsumer?.(pvc)) return [];
  return [make(ctx, 'persistentvolumeclaims', pvc, 'pending', 'warning', 'Claim pending', `Not bound after ${formatDuration(ctx.now - time(meta(pvc).creationTimestamp))}`, meta(pvc).creationTimestamp)];
}

function nodeProblems(node, ctx) {
  const out = [];
  const ready = condition(node, 'Ready');
  if (ready?.status !== 'True') out.push(make(ctx, 'nodes', node, 'not-ready', 'critical', 'Node not ready', ready?.message || ready?.reason || 'The node reports no Ready condition', ready?.lastTransitionTime || null));
  for (const type of ['MemoryPressure', 'DiskPressure', 'PIDPressure']) {
    const c = condition(node, type);
    if (c?.status === 'True') out.push(make(ctx, 'nodes', node, type.toLowerCase(), 'critical', type.replace('Pressure', ' pressure'), c.message || '', c.lastTransitionTime));
  }
  if (node.spec?.unschedulable) out.push(make(ctx, 'nodes', node, 'cordoned', 'info', 'Cordoned', 'The node does not accept new pods'));
  return out;
}

function argoProblems(app, ctx) {
  const out = [];
  const sync = app.status?.sync?.status; const health = app.status?.health?.status;
  // A plain title, Argo CD's own word leading the second line, like the other Problems rows.
  const detail = (word, message = '') => [`Argo CD: ${word}`, message].filter(Boolean).join(' · ');
  // An error condition (ComparisonError: the repository cannot be read, InvalidSpecError, …) is
  // the cause behind Missing and Unknown: it leads the second line when health says nothing more.
  const error = (Array.isArray(app.status?.conditions) ? app.status.conditions : []).find(c => /Error$/.test(c?.type || '') && c.message);
  // Argo CD often starts the message with the type already ("ComparisonError: rpc error: …"): say it once.
  const cause = !error ? '' : error.message.startsWith(error.type) ? error.message : `${error.type}: ${error.message}`;
  const message = app.status?.health?.message || cause;
  if (health === 'Degraded') out.push(make(ctx, 'applications.argoproj.io', app, 'health', 'critical', 'Application is degraded', detail('Degraded', message)));
  else if (health === 'Missing') out.push(make(ctx, 'applications.argoproj.io', app, 'health', 'critical', 'Resources are missing from the cluster', detail('Missing', message)));
  else if (health === 'Unknown') out.push(make(ctx, 'applications.argoproj.io', app, 'health', 'info', 'Health is unknown', detail('health Unknown', message)));
  if (sync === 'OutOfSync') out.push(make(ctx, 'applications.argoproj.io', app, 'sync', 'warning', 'Out of sync with its source', detail('OutOfSync')));
  else if (sync === 'Unknown') out.push(make(ctx, 'applications.argoproj.io', app, 'sync', 'info', 'Sync state is unknown', detail('sync Unknown', cause)));
  return out;
}

const RULES = {
  pods: podProblems, deployments: (i, c) => workloadProblems('deployments', i, c), statefulsets: (i, c) => workloadProblems('statefulsets', i, c),
  daemonsets: (i, c) => workloadProblems('daemonsets', i, c), jobs: jobProblems, persistentvolumeclaims: pvcProblems, nodes: nodeProblems, namespaces: namespaceProblems, cronjobs: cronJobProblems, resourcequotas: quotaProblems,
  secrets: secretProblems, storageclasses: () => [], // read for the claim rule only
  events: () => [], // FailedCreate events only, read for the workload rule
  horizontalpodautoscalers: hpaProblems,
  'applications.argoproj.io': argoProblems, 'certificates.cert-manager.io': certificateProblems,
};
export const RESOURCES = Object.keys(RULES);
// The singular name a row shows for its kind.
const KIND_LABELS = { pods: 'Pod', deployments: 'Deployment', statefulsets: 'StatefulSet', daemonsets: 'DaemonSet', jobs: 'Job', cronjobs: 'CronJob', persistentvolumeclaims: 'PVC', nodes: 'Node', namespaces: 'Namespace', resourcequotas: 'ResourceQuota', secrets: 'Secret', horizontalpodautoscalers: 'HPA', 'applications.argoproj.io': 'Application', 'certificates.cert-manager.io': 'Certificate', cluster: 'Cluster' };
export const kindLabel = resource => KIND_LABELS[resource] || resource;
// Feed options per resource: only TLS Secrets are worth watching for Problems.
export const RESOURCE_OPTIONS = { secrets: { fieldSelector: 'type=kubernetes.io/tls' }, events: { fieldSelector: 'reason=FailedCreate' } };

// Problems of one resource kind. ctx: { context, now (ms), firstSeen?(id) -> ms }.
export function evaluate(resource, items, ctx) {
  const rule = RULES[resource];
  if (!rule) return [];
  const out = [];
  for (const item of items || []) { try { out.push(...rule(item, ctx)); } catch { /* A malformed object must not hide the others. */ } }
  return out;
}

const RANK = { critical: 0, warning: 1, info: 2 };
export const bySeverity = (a, b) => RANK[a.severity] - RANK[b.severity] || (a.namespace || '').localeCompare(b.namespace || '') || (a.name || '').localeCompare(b.name || '');

export function counts(problems) {
  const out = { critical: 0, warning: 0, info: 0 };
  for (const problem of problems) out[problem.severity]++;
  return out;
}
