// The "Diagnosis" card at the top of an unhealthy pod's or workload's details: what is wrong, why,
// and the next step one click away. Fills in after the events (and nodes, when scheduling) arrive.
import { el, button, get, toast, hooks } from './kit.js';
import { diagnosePod, diagnosePods, diagnoseWorkload, diagnoseDeletion } from './diagnose.js';
import { diagnoseCronJob } from './cronjobs-core.js';
import { volumeProblem } from './volumes-core.js';
import { openExpand } from './volume-expand.js';
import { diagnoseNode, diagnoseService, diagnoseIngress, diagnosePendingClaim, diagnoseHPA } from './diagnose-objects.js';
import { healthTone, workloadState, replicaCounts } from './health.js';
import { selectorText, matchesSelector } from './format.js';
import { logsFor, rollback, cronJobAction } from './ops.js';

const WORKLOADS = new Set(['deployments', 'statefulsets', 'daemonsets', 'replicasets', 'jobs']);
// `code` spans for the parts of a sentence written in backticks.
const rich = text => String(text || '').split(/(`[^`]+`)/).map(part => (part.startsWith('`') && part.endsWith('`') ? el('code', { text: part.slice(1, -1) }) : part));
const eventTime = event => new Date(event.lastTimestamp || event.eventTime || event.metadata?.creationTimestamp || 0).getTime();

async function podEvents(selected, uid) {
  const response = await get('/api/events', { context: selected.context, namespace: selected.namespace || '*', ...(uid ? { fieldSelector: `involvedObject.uid=${uid}` } : {}) });
  return (response.items || []).sort((a, b) => eventTime(b) - eventTime(a));
}
const needsNodes = pods => pods.some(pod => (pod.status?.conditions || []).some(c => (c.type === 'PodScheduled' && c.status === 'False') || (c.type === 'Ready' && c.reason === 'NodeNotReady')));
async function nodesFor(selected, pods) {
  if (!needsNodes(pods)) return [];
  try { return (await get('/api/resources', { context: selected.context, resource: 'nodes' })).items || []; } catch { return []; }
}

// A log step of the Diagnosis opens the dock and closes the details, which would cover the right half
// of the dock (Previous, Follow, search); focus goes to the log, and Enter on the row reopens the details.
function logsInDock(target, options) {
  const session = logsFor(target, options);
  hooks.closeDrawer?.({ restoreFocus: true });
  session?.root?.querySelector('.log-output')?.focus({ preventScroll: true });
}

function actionButtons(finding, selected, pod) {
  const target = pod ? { context: selected.context, namespace: selected.namespace, resource: 'pods', name: pod.metadata.name, item: pod } : selected;
  const buttons = [];
  for (const action of finding.actions || []) {
    if (action === 'previous-logs' && target.resource === 'pods') buttons.push(button('Logs of the crashed run', () => logsInDock(target, { previous: true, container: finding.container }), 'compact primary'));
    if (action === 'logs') buttons.push(button(target.resource === 'pods' ? 'Logs' : 'Logs (all pods)', () => logsInDock(target, finding.container ? { container: finding.container } : {}), 'compact'));
    if (action === 'events') buttons.push(button('Events', () => document.getElementById('resource-tab-events')?.click(), 'compact'));
    if (action === 'suspend' && selected.resource === 'cronjobs') buttons.push(button('Suspend', () => cronJobAction(selected, 'suspend').catch(error => toast(error.message, true)), 'compact'));
    if (action === 'resume' && selected.resource === 'cronjobs') buttons.push(button('Resume', () => cronJobAction(selected, 'resume').catch(error => toast(error.message, true)), 'compact primary'));
    if (action === 'expand') buttons.push(button('Expand…', () => openExpand(selected.context, selected.namespace, selected.item.metadata.name).catch(error => toast(error.message, true)), 'compact primary'));
    if (action === 'yaml') buttons.push(button('Edit YAML', () => document.getElementById('resource-tab-yaml')?.click(), 'compact'));
    if (action === 'rollback' && selected.resource === 'deployments') {
      const revision = Number(selected.item.metadata?.annotations?.['deployment.kubernetes.io/revision']);
      if (revision > 1) buttons.push(button(`Roll back to revision ${revision - 1}`, () => rollback(selected, revision - 1).catch(error => toast(error.message, true)), 'compact'));
    }
  }
  if (finding.open) buttons.push(button(finding.open.label, () => hooks.showResource(finding.open.item, finding.open.resource), 'compact'));
  // A workload's card: the pod it is about one click away (the first, when several fail the same way).
  if (pod && selected.resource !== 'pods' && finding.open?.resource !== 'pods') buttons.push(button(`Open pod ${pod.metadata.name}`, () => hooks.showResource(pod, 'pods'), 'compact'));
  return buttons;
}

function card(findings, selected, { podsByName = new Map(), headline = '' } = {}) {
  const worst = findings.some(f => f.tone === 'bad') ? 'bad' : 'warn';
  const [first, ...rest] = findings;
  const pod = podsByName.get(first.pods?.[0]) || (selected.resource === 'pods' ? selected.item : null);
  return el('section', { class: `diagnosis ${worst}`, role: 'status', 'aria-label': 'Diagnosis' },
    el('div', { class: 'diagnosis-eyebrow' }, el('span', { class: 'diagnosis-mark', text: worst === 'bad' ? '!' : 'i' }), 'Diagnosis', headline ? el('span', { class: 'diagnosis-headline', text: headline }) : null),
    el('h3', { class: 'diagnosis-title' }, first.title, first.pods?.length ? el('span', { class: 'diagnosis-count', text: `${first.pods.length} pod${first.pods.length === 1 ? '' : 's'}` }) : null),
    el('p', { class: 'diagnosis-text' }, rich(first.text)),
    first.hints?.length ? el('ul', { class: 'diagnosis-hints' }, first.hints.map(hint => el('li', {}, rich(hint)))) : null,
    el('div', { class: 'actions diagnosis-actions' }, actionButtons(first, selected, selected.resource === 'pods' ? null : pod)),
    rest.length ? el('details', { class: 'diagnosis-more' }, el('summary', { text: `${rest.length} more finding${rest.length === 1 ? '' : 's'}` }),
      rest.map(finding => el('div', { class: `diagnosis-extra ${finding.tone}` }, el('b', {}, finding.title, finding.pods?.length ? ` · ${finding.pods.length} pod${finding.pods.length === 1 ? '' : 's'}` : ''), el('p', {}, rich(finding.text)), finding.hints?.length ? el('p', { class: 'muted' }, rich(finding.hints[0])) : null))) : null);
}

// Something deleted that is still there: why, from its own fields (and its node, or the pods that
// mount a claim).
function deletionCard(selected) {
  const host = el('div', { class: 'diagnosis-slot' });
  (async () => {
    try {
      const { item, resource } = selected;
      let node = null; let pods = [];
      if (resource === 'pods' && item.spec?.nodeName) node = ((await get('/api/resources', { context: selected.context, resource: 'nodes' })).items || []).find(n => n.metadata?.name === item.spec.nodeName) || null;
      if (resource === 'persistentvolumeclaims') pods = (await get('/api/resources', { context: selected.context, resource: 'pods', namespace: item.metadata.namespace })).items || [];
      const findings = diagnoseDeletion(resource, item, { node, pods });
      if (findings.length) host.replaceChildren(card(findings, selected));
    } catch (error) {
      if (error?.name !== 'AbortError') host.replaceChildren(el('div', { class: 'callout warn', text: `Could not diagnose: ${error.message}` }));
    }
  })();
  return host;
}

// A CronJob: suspended, blocked by an old run, too many missed starts, a failed last run, late.
function cronJobCard(selected) {
  const host = el('div', { class: 'diagnosis-slot' });
  (async () => {
    try {
      const { item } = selected;
      const [jobs, events] = await Promise.all([
        get('/api/resources', { context: selected.context, resource: 'jobs', namespace: item.metadata.namespace }).then(r => r.items || []),
        podEvents(selected, item.metadata?.uid),
      ]);
      const findings = diagnoseCronJob(item, { jobs, events });
      if (findings.length) host.replaceChildren(card(findings, selected));
    } catch (error) {
      if (error?.name !== 'AbortError') host.replaceChildren(el('div', { class: 'callout warn', text: `Could not diagnose: ${error.message}` }));
    }
  })();
  return host;
}

// A card filled by an async diagnosis of one object; nothing is shown when it finds nothing.
function asyncCard(selected, diagnose) {
  const host = el('div', { class: 'diagnosis-slot' });
  (async () => {
    try {
      const findings = await diagnose();
      if (findings.length) host.replaceChildren(card(findings, selected));
    } catch (error) {
      if (error?.name !== 'AbortError') host.replaceChildren(el('div', { class: 'callout warn', text: `Could not diagnose: ${error.message}` }));
    }
  })();
  return host;
}
const listOf = (selected, resource, namespace) => get('/api/resources', { context: selected.context, resource, ...(namespace ? { namespace } : {}) }).then(r => r.items || []);
// A bound claim at 85 % or more, from the volume usage the list has read.
const fillingUp = (pvc, context) => (pvc.status?.phase === 'Bound' ? volumeProblem(hooks.volumeOf?.(context, pvc.metadata?.namespace, pvc.metadata?.name)) : null);
// Diagnoses of objects other than pods and workloads, by resource. Each runs only when it may find something.
const OBJECT_DIAGNOSES = {
  nodes: { when: item => healthTone('nodes', item) !== 'good', run: async selected => diagnoseNode(selected.item, { pods: await listOf(selected, 'pods', '*') }) },
  services: { when: item => Boolean(item.spec?.selector) && item.spec?.type !== 'ExternalName', run: async selected => diagnoseService(selected.item, { pods: await listOf(selected, 'pods', selected.item.metadata.namespace) }) },
  persistentvolumeclaims: { when: (item, selected) => item.status?.phase === 'Pending' || Boolean(fillingUp(item, selected.context)), run: async selected => {
    const full = fillingUp(selected.item, selected.context);
    if (full) return [{ tone: full.severity === 'critical' ? 'bad' : 'warn', code: 'pvc-full', title: full.title, text: full.detail, hints: ['Expand it when its StorageClass allows that, or free space in the volume.'], actions: ['expand'] }]; const ns = selected.item.metadata.namespace; const [storageClasses, events, pods] = await Promise.all([listOf(selected, 'storageclasses'), podEvents(selected, selected.item.metadata?.uid), listOf(selected, 'pods', ns)]); return diagnosePendingClaim(selected.item, { storageClasses, events, pods }); } },
  horizontalpodautoscalers: { when: () => true, run: async selected => diagnoseHPA(selected.item, { events: await podEvents(selected, selected.item.metadata?.uid) }) },
  ingresses: { when: () => true, run: async selected => { const ns = selected.item.metadata.namespace; const [services, secrets] = await Promise.all([listOf(selected, 'services', ns), (selected.item.spec?.tls || []).length ? listOf(selected, 'secrets', ns) : []]); return diagnoseIngress(selected.item, { services, secrets }); } },
};

export function diagnosisCard(selected) {
  const item = selected.item; const resource = selected.resource;
  const objectDiagnosis = OBJECT_DIAGNOSES[resource];
  if (objectDiagnosis && !item?.metadata?.deletionTimestamp) return objectDiagnosis.when(item, selected) ? asyncCard(selected, () => objectDiagnosis.run(selected)) : null;
  if (resource === 'cronjobs' && !item?.metadata?.deletionTimestamp) return cronJobCard(selected);
  if (item?.metadata?.deletionTimestamp && ['pods', 'namespaces', 'persistentvolumeclaims'].includes(resource)) return deletionCard(selected);
  const isPod = resource === 'pods';
  if (!isPod && !WORKLOADS.has(resource)) return null;
  const tone = healthTone(resource, item);
  if (tone !== 'bad' && tone !== 'warn') return null;
  const host = el('div', { class: 'diagnosis-slot' });
  (async () => {
    try {
      if (isPod) {
        const events = await podEvents(selected, item.metadata?.uid);
        const findings = diagnosePod(item, { events, nodes: await nodesFor(selected, [item]) });
        if (findings.length) host.replaceChildren(card(findings, selected));
        return;
      }
      const selector = item.spec?.selector;
      const query = { context: selected.context, resource: 'pods', namespace: selected.namespace, ...(selector?.matchLabels && !selector.matchExpressions?.length ? { labelSelector: selectorText(selector) } : {}) };
      const pods = ((await get('/api/resources', query)).items || []).filter(pod => (pod.metadata?.ownerReferences || []).some(ref => ref.uid === item.metadata?.uid) || (selector && matchesSelector(selector, pod.metadata?.labels || {})));
      const unhealthy = pods.filter(pod => ['bad', 'warn'].includes(healthTone('pods', pod)));
      const state = resource === 'jobs' ? null : workloadState(resource, item);
      const all = await podEvents(selected, '');
      // What refuses the controller (quota, admission, a Job that gave up) comes first: it explains
      // the pods that are missing, which the pods themselves cannot.
      let findings = diagnoseWorkload(resource, item, { events: all });
      if (unhealthy.length) {
        const names = new Set(unhealthy.map(pod => pod.metadata.name));
        const eventsByPod = new Map();
        for (const event of all) { const name = event.involvedObject?.name; if (names.has(name)) { if (!eventsByPod.has(name)) eventsByPod.set(name, []); eventsByPod.get(name).push(event); } }
        findings = [...findings, ...diagnosePods(unhealthy, { eventsByPod, nodes: await nodesFor(selected, unhealthy) })];
      }
      // A refusal by a ResourceQuota gets a button to that quota.
      for (const finding of findings.filter(f => f.quota && !f.open)) {
        const quotas = (await get('/api/resources', { context: selected.context, resource: 'resourcequotas', namespace: item.metadata.namespace }).catch(() => ({ items: [] }))).items || [];
        const quota = quotas.find(q => q.metadata?.name === finding.quota);
        if (quota) finding.open = { resource: 'resourcequotas', item: quota, label: `Open ResourceQuota ${finding.quota}` };
      }
      if (!findings.length && state && state.tone !== 'good') findings = [{ tone: state.tone, code: 'state', title: state.label, text: state.detail || '', hints: state.label === 'Rollout stuck' ? ['The rollout passed its progress deadline. Look at the newest pods, or roll back.'] : [], actions: ['events', ...(resource === 'deployments' ? ['rollback'] : [])] }];
      if (findings.length) host.replaceChildren(card(findings, selected, { podsByName: new Map(pods.map(pod => [pod.metadata.name, pod])), headline: state ? `${state.label} · ${replicaCounts(resource, item).ready}/${replicaCounts(resource, item).desired} ready` : '' }));
    } catch (error) {
      if (error?.name !== 'AbortError') host.replaceChildren(el('div', { class: 'callout warn', text: `Could not diagnose: ${error.message}` }));
    }
  })();
  return host;
}
