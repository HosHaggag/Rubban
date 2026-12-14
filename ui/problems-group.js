// Groups the Problems inbox so it reads like a to-do list: the pods of one workload that fail the
// same way become one row ("checkout-worker · 2 pods"), and a pod's "keeps restarting" warning is
// folded into its crash-loop row. A workload that is only "N/M available" because of its failing pods
// becomes one row per cause, titled by the cause, with those pods inside. Pure: no DOM.
import { CRASH_LOOP, FEWER_REPLICAS } from './problems-rules.js';

// The workload a pod belongs to, from its generated name (Deployment: name-<rs hash>-<pod hash>;
// StatefulSet: name-<ordinal>; DaemonSet and Job: name-<hash>).
export function workloadOfPod(name = '') {
  return name.match(/^(.+)-(?=[a-z]*\d)[a-z0-9]{6,10}-[a-z0-9]{5}$/)?.[1] || name.match(/^(.+)-\d+$/)?.[1] || name.match(/^(.+)-[a-z0-9]{5}$/)?.[1] || name;
}

const RANK = { critical: 0, warning: 1, info: 2 };
// Kubernetes alternates between these names for one failure; group them as one.
export const sameFailure = title => String(title || '').replace(/^ErrImagePull$/, 'ImagePullBackOff').replace(/^(RunContainerError|Error)$/, CRASH_LOOP).replace(/^CrashLoopBackOff$/, CRASH_LOOP);

export function groupProblems(problems) {
  // A pod that is already reported critical needs no separate warning ("N restarts", "Pending", "Not ready").
  const critical = new Set(problems.filter(p => p.resource === 'pods' && p.severity === 'critical').map(p => `${p.context}|${p.namespace}|${p.name}`));
  const kept = problems.filter(p => !(p.resource === 'pods' && p.severity !== 'critical' && critical.has(`${p.context}|${p.namespace}|${p.name}`)));
  const groups = new Map();
  for (const problem of kept) {
    // A pod's row is its real owner when the record says (workload: { kind, name }, or null for a pod
    // without one); the name pattern is only a fallback for records that do not say.
    const workload = problem.resource === 'pods' ? problem.workload : undefined;
    const owner = problem.resource !== 'pods' ? problem.name : workload ? workload.name : workload === null ? problem.name : workloadOfPod(problem.name);
    const ownerKey = workload ? `${workload.kind}/${workload.name}` : workload === null ? `pod/${problem.name}` : owner;
    const key = [problem.context, problem.resource, problem.namespace, ownerKey, problem.severity, sameFailure(problem.title)].join('|');
    const group = groups.get(key);
    if (!group) { groups.set(key, { ...problem, owner, members: [problem] }); continue; }
    group.members.push(problem);
    if (problem.since && (!group.since || new Date(problem.since) < new Date(group.since))) group.since = problem.since;
  }
  return foldIntoWorkloads([...groups.values()]).sort((a, b) => (RANK[a.severity] ?? 3) - (RANK[b.severity] ?? 3) || a.context.localeCompare(b.context) || (a.namespace || '').localeCompare(b.namespace || '') || a.owner.localeCompare(b.owner));
}

// The workload resource a pod's owner kind names, for the kinds whose "N/M available" row a pod explains.
const WORKLOAD_RESOURCE = { Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets' };
// Its row says only that: title FEWER_REPLICAS, detail "N/M available".
const AVAILABLE = /^\d+\/\d+ available$/;

// The id of the "N/M available" problem of the workload a pod belongs to, or '' when it has none of
// those kinds. A snooze of that row also hides the pods it absorbs, whatever their names become.
export function workloadProblemId(problem) {
  const resource = problem?.resource === 'pods' ? WORKLOAD_RESOURCE[problem.workload?.kind] : '';
  return resource ? [problem.context, resource, problem.namespace || '', problem.workload.name, 'unavailable'].join('|') : '';
}

// The id of one cause of a workload's "N/M available" row: the workload's id and the failure, so it
// stays while pods are replaced and two causes of one workload are snoozed apart.
export const causeId = (workloadId, title) => `${workloadId}|cause:${sameFailure(title)}`;

// A workload row that says only "N/M available" takes the rows of its failing pods: one row per cause,
// with an id per cause (causeId), the cause as the title and the count kept as the second fact. A
// workload whose cause is its own ("Pods cannot be created") is left as it is.
function foldIntoWorkloads(rows) {
  const symptoms = new Map();
  for (const row of rows) if (row.resource !== 'pods' && row.id.endsWith('|unavailable') && row.title === FEWER_REPLICAS && AVAILABLE.test(row.detail)) symptoms.set(row.id, row);
  if (!symptoms.size) return rows;
  const causes = new Map(); // workload row id -> pod groups
  for (const row of rows) {
    const id = workloadProblemId(row);
    if (id && symptoms.has(id)) { if (!causes.has(id)) causes.set(id, []); causes.get(id).push(row); }
  }
  const out = [];
  for (const row of rows) {
    if (row.resource === 'pods' && causes.has(workloadProblemId(row))) continue;
    const pods = causes.get(row.id);
    if (!row.id || !pods || row.resource === 'pods') { out.push(row); continue; }
    for (const group of pods) {
      const id = causeId(row.id, group.title);
      out.push({ ...row, id, title: group.title, detail: [row.detail, group.detail].filter(Boolean).join(' · '), owner: row.name, since: earliest(row.since, group.since),
        members: [{ ...row, id }], pods: group.members });
    }
  }
  return out;
}
const earliest = (a, b) => (!a ? b : !b ? a : new Date(b) < new Date(a) ? b : a);

// Severity counts of the rows (incidents), with the clusters and namespaces they are in.
export function totalsOf(problems) {
  const totals = { critical: 0, warning: 0, info: 0, clusters: new Set(), namespaces: new Set() };
  for (const p of problems) { totals[p.severity] = (totals[p.severity] || 0) + 1; totals.clusters.add(p.context); if (p.namespace) totals.namespaces.add(`${p.context}/${p.namespace}`); }
  return totals;
}
