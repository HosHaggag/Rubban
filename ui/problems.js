// The problems inbox: one set of live feeds per cluster that has a tab open, judged by problems-rules.js.
// No DOM here; app.js passes liveList in and draws the result.
import { RESOURCES, RESOURCE_OPTIONS, evaluate, bySeverity, counts, FEWER_REPLICAS } from './problems-rules.js';
import { waitsForFirstConsumer, claimsInUse, workloadOf } from './diagnose-objects.js';
import { groupProblems, workloadProblemId, causeId } from './problems-group.js';
import { eventLastSeen } from './format.js';

// Problems follow the feeds within a second; recomputing every pod more often costs a busy cluster dearly.
const DEBOUNCE_MS = 1000;
const TICK_MS = 30_000;
const RETRY_MS = 30_000;
const SNOOZE_MS = 60 * 60_000;
const SNOOZE_KEY = 'rubban.problems.snoozed';
const VOLUMES_MS = 60_000;


const WORKLOAD_RESOURCE = { Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets' };
// When the newest pod of each workload was created, as "resource|namespace|name" -> ms.
function newestPodPerWorkload(pods) {
  const out = new Map();
  for (const pod of pods) {
    const w = workloadOf(pod); const resource = w && WORKLOAD_RESOURCE[w.kind];
    const created = Date.parse(pod.metadata?.creationTimestamp);
    if (!resource || !Number.isFinite(created)) continue;
    const key = `${resource}|${w.namespace}|${w.name}`;
    if (!(out.get(key) >= created)) out.set(key, created);
  }
  return out;
}
const eventTime = event => Date.parse(eventLastSeen(event)) || 0;

export function createProblemStore({ liveList, fetchVolumes = null, hasArgo = () => false, hasCertManager = () => false, readStore = (key, fallback) => fallback, writeStore = () => {}, now = Date.now, setTimer = setTimeout, clearTimer = clearTimeout, onChange = () => {} }) {
  const entries = new Map(); // context -> { abort, raw: Map(resource -> items), seen: Map(id -> ms), errors: Map(resource -> error), subscribed, problems, retry: Map }
  const rendered = new Set();
  let wanted = new Set();
  let debounce = null; let tickTimer = null; let lastSignature = '';

  const snoozed = () => { const map = readStore(SNOOZE_KEY, {}); return map && typeof map === 'object' ? map : {}; };
  const isSnoozed = id => (snoozed()[id] || 0) > now();

  function recompute(context) {
    const entry = entries.get(context);
    if (!entry) return;
    const asked = new Set();
    const at = now();
    const owned = new Set((entry.raw.get('certificates.cert-manager.io') || []).map(cert => `${cert.metadata?.namespace}/${cert.spec?.secretName}`));
    const classes = entry.raw.get('storageclasses') || []; const pods = entry.raw.get('pods') || []; const refusals = entry.raw.get('events') || [];
    let inUse = null; // the claims pods use, read from the pods once per recompute and only when a claim asks
    // A refusal counts only when no pod of the workload was created after it: once one was, the
    // controller got through, and an hour-old FailedCreate event must not name the wrong cause.
    let born = null;
    const failedCreate = (resource, item) => {
      if (!refusals.length) return refusals;
      born ??= newestPodPerWorkload(pods);
      const since = born.get(`${resource}|${item.metadata?.namespace}|${item.metadata?.name}`);
      return since ? refusals.filter(event => eventTime(event) > since) : refusals;
    };
    const ctx = { context, now: at, failedCreate, waitsForFirstConsumer: pvc => waitsForFirstConsumer(pvc, classes, pods, inUse ??= claimsInUse(pods)), ownedByCertificate: (namespace, name) => owned.has(`${namespace}/${name}`), volume: (namespace, name) => entry.volumes?.get(`${namespace}/${name}`) || null, firstSeen: id => { asked.add(id); if (!entry.seen.has(id)) entry.seen.set(id, at); return entry.seen.get(id); } };
    const problems = [];
    for (const [resource, items] of entry.raw) problems.push(...evaluate(resource, items, ctx));
    for (const id of [...entry.seen.keys()]) if (!asked.has(id)) entry.seen.delete(id);
    // One feed refused (a namespace-scoped user cannot watch nodes) is not an unreachable cluster: only when
    // every feed failed is the cluster reported.
    if (entry.errors.size && entry.errors.size >= entry.subscribed) {
      const error = [...entry.errors.values()].find(item => item.code === 'credentials') || entry.errors.values().next().value;
      problems.push({ id: `${context}|cluster||${context}|unreachable`, context, resource: 'cluster', namespace: '', name: context, severity: 'info', title: 'Cluster not reachable', detail: error.message, since: null, credentials: error.code === 'credentials' });
    }
    entry.problems = problems;
    // The first complete reading: every feed has answered (with items or a refusal) and the claims'
    // usage has been read once, and the problems above were computed from all of it. Until then the
    // counts only climb as feeds arrive, so the Overview tile says Loading… instead.
    if (!entry.complete && entry.volumesRead && [...entry.feeds].every(resource => entry.raw.has(resource) || entry.errors.has(resource))) entry.complete = true;
  }
  // What the UI shows: only a change in it is worth redrawing the tab bar and the page for.
  // A snooze that ends is such a change too.
  const signature = () => `${Object.values(snoozed()).filter(until => until > now()).length} snoozed;` + [...entries].map(([context, entry]) => `${context}${entry.complete ? '' : '?'}:${entry.problems.map(problem => `${problem.id}/${problem.severity}/${problem.title}`).join(',')}`).join(';');
  function recomputeAll() {
    for (const context of entries.keys()) recompute(context);
    const next = signature();
    if (next !== lastSignature) { lastSignature = next; onChange(); }
  }
  function schedule() { if (!debounce) debounce = setTimer(() => { debounce = null; recomputeAll(); }, DEBOUNCE_MS); }

  function subscribe(context, entry, resource) {
    entry.feeds.add(resource);
    liveList({ resource, context, namespace: '*', ...(RESOURCE_OPTIONS[resource] || {}), signal: entry.abort.signal,
      onData: items => { entry.errors.delete(resource); entry.raw.set(resource, items); schedule(); },
      onError: error => {
        entry.errors.set(resource, { message: error?.message || 'Unknown error', code: error?.code, status: error?.status });
        entry.raw.delete(resource);
        schedule();
        // A refusal will not change by asking again; anything else is retried while the cluster stays open.
        if (error?.status === 403) return;
        entry.retry.set(resource, setTimer(() => { if (entries.get(context) === entry && !entry.abort.signal.aborted) subscribe(context, entry, resource); }, RETRY_MS));
      } });
  }

  // How full the claims are: GET /api/volumes once a minute while the cluster has a tab. A cluster
  // that refuses it (no nodes/proxy) is not asked again.
  function pollVolumes(context, entry) {
    if (!fetchVolumes) { entry.volumesRead = true; return; }
    if (entry.abort.signal.aborted) return;
    fetchVolumes(context, entry.abort.signal).then(data => {
      if (entries.get(context) !== entry) return;
      entry.volumesRead = true;
      entry.volumes = new Map((data?.items || []).map(item => [`${item.namespace}/${item.name}`, item]));
      schedule();
      if (data?.permitted !== false) entry.retry.set('volumes', setTimer(() => pollVolumes(context, entry), VOLUMES_MS));
    }, () => {
      if (entries.get(context) !== entry || entry.abort.signal.aborted) return;
      if (!entry.volumesRead) { entry.volumesRead = true; schedule(); }
      entry.retry.set('volumes', setTimer(() => pollVolumes(context, entry), VOLUMES_MS));
    });
  }

  function start(context) {
    const entry = { abort: new AbortController(), raw: new Map(), seen: new Map(), errors: new Map(), subscribed: 0, feeds: new Set(), complete: false, volumesRead: false, problems: [], retry: new Map(), argo: false, volumes: null };
    entries.set(context, entry);
    pollVolumes(context, entry);
    for (const resource of RESOURCES) {
      if (resource === 'applications.argoproj.io') { if (!hasArgo(context)) continue; entry.argo = true; }
      if (resource === 'certificates.cert-manager.io') { if (!hasCertManager(context)) continue; entry.certManager = true; }
      entry.subscribed++;
      subscribe(context, entry, resource);
    }
  }
  function stop(context) {
    const entry = entries.get(context);
    if (!entry) return;
    entry.abort.abort();
    for (const timer of entry.retry.values()) clearTimer(timer);
    entries.delete(context);
  }

  // A snoozed problem is hidden; so is a pod whose workload's "N/M available" row is snoozed, since that
  // row is where the pod is shown (its replacements get new names, the workload keeps its id).
  // The snoozes are read once per list, not once per problem.
  // A snooze of one cause of a workload's row (causeId) hides the pods failing that way; when every
  // failing pod of the workload is hidden like that, its bare "N/M available" row goes too.
  const visible = list => {
    const map = snoozed(); const at = now(); const off = id => (map[id] || 0) > at;
    const podKey = problem => `${problem.context}|${problem.namespace}|${problem.name}`;
    // Pods whose critical failure is a snoozed cause: their lesser warnings (Pending, Not ready) go with it,
    // as Problems folds them into that failure anyway.
    const quietPods = new Set(list.filter(problem => problem.resource === 'pods' && problem.severity === 'critical' && workloadProblemId(problem) && off(causeId(workloadProblemId(problem), problem.title))).map(podKey));
    const shown = new Set(); const snoozedCause = new Set();
    const kept = list.filter(problem => {
      if (off(problem.id)) return false;
      const workload = problem.resource === 'pods' ? workloadProblemId(problem) : '';
      if (!workload) return true;
      if (off(workload)) return false;
      if (off(causeId(workload, problem.title)) || (problem.severity !== 'critical' && quietPods.has(podKey(problem)))) { snoozedCause.add(workload); return false; }
      shown.add(workload); return true;
    });
    return snoozedCause.size ? kept.filter(problem => !(snoozedCause.has(problem.id) && !shown.has(problem.id) && problem.title === FEWER_REPLICAS)) : kept;
  };

  // The ids a snooze of this problem can be kept under: its own, its workload's and that of its cause.
  const snoozeIds = problem => { const workload = workloadProblemId(problem); return workload ? [problem.id, workload, causeId(workload, problem.title)] : [problem.id]; };
  const idsOf = row => [row, ...(row.members || []), ...(row.pods || [])].flatMap(snoozeIds);
  // What a snooze hides now, as the rows Problems would show, each with the time it comes back. A pod's row is
  // its workload's: that is there to be folded into (problems-group.js) even while another cause keeps it visible.
  const snoozedRows = list => {
    const kept = new Set(visible(list)); const hidden = list.filter(problem => !kept.has(problem));
    if (!hidden.length) return [];
    const workloads = new Set(hidden.map(workloadProblemId)); const map = snoozed();
    const rows = groupProblems([...hidden, ...[...kept].filter(problem => workloads.has(problem.id))]);
    return rows.map(row => ({ ...row, snoozedUntil: Math.max(...idsOf(row).map(id => map[id] || 0)) })).filter(row => row.snoozedUntil > now());
  };
  const byContext = (a, b) => a.context.localeCompare(b.context) || bySeverity(a, b);

  const api = {
    // Called whenever tabs change: subscribe for new clusters (once rendered), drop the ones no tab shows.
    sync(contexts) {
      wanted = new Set([...contexts].filter(Boolean));
      let changed = false;
      for (const context of [...entries.keys()]) if (!wanted.has(context)) { stop(context); changed = true; }
      for (const context of wanted) if (rendered.has(context) && !entries.has(context)) { start(context); changed = true; }
      // Argo CD may have been discovered after the feeds started.
      for (const [context, entry] of entries) if (hasArgo(context) && !entry.argo) { entry.argo = true; entry.subscribed++; subscribe(context, entry, 'applications.argoproj.io'); }
      for (const [context, entry] of entries) if (hasCertManager(context) && !entry.certManager) { entry.certManager = true; entry.subscribed++; subscribe(context, entry, 'certificates.cert-manager.io'); }
      if (changed) { lastSignature = signature(); onChange(); }
      if (entries.size && !tickTimer) tickTimer = setTimer(function tick() { recomputeAll(); tickTimer = entries.size ? setTimer(tick, TICK_MS) : null; }, TICK_MS);
    },
    // The first render of a tab on this cluster has happened: the feeds may open.
    contextRendered(context) { if (context && !rendered.has(context)) { rendered.add(context); api.sync(wanted); } },
    all() { return visible([...entries.values()].flatMap(entry => entry.problems)).sort(byContext); },
    // The snoozed rows of one cluster, or of all.
    snoozed(context) { return [...entries].filter(([name]) => !context || name === context).flatMap(([, entry]) => snoozedRows(entry.problems)).sort(byContext); },
    // The counts are of incidents, the rows Problems shows: a workload and the pods that explain it are one.
    countsFor(context) { return counts(groupProblems(visible(entries.get(context)?.problems || []))); },
    // Whether the cluster has had a first complete reading, so its counts mean something (the Overview
    // tile): every feed answered and the problems were computed from all of them.
    ready(context) { return Boolean(entries.get(context)?.complete); },
    totals() { return counts(groupProblems(api.all())); },
    contexts() { return [...entries.keys()]; },
    // The last usage read for a claim of an open cluster, or null.
    volume(context, namespace, name) { return entries.get(context)?.volumes?.get(`${namespace}/${name}`) || null; },
    snooze(id) {
      const map = snoozed();
      for (const key of Object.keys(map)) if (map[key] <= now()) delete map[key];
      map[id] = now() + SNOOZE_MS;
      writeStore(SNOOZE_KEY, map); lastSignature = signature();
      onChange();
    },
    // Ends the snooze of one of those rows, whichever id it was kept under.
    wake(row) {
      const map = snoozed();
      for (const id of idsOf(row)) delete map[id];
      writeStore(SNOOZE_KEY, map); lastSignature = signature();
      onChange();
    },
    isSnoozed,
    destroy() { for (const context of [...entries.keys()]) stop(context); clearTimer(debounce); clearTimer(tickTimer); debounce = tickTimer = null; },
  };
  return api;
}
