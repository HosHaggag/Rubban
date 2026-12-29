// Right-click menus on the page: which part has which menu, and what the items do. The lists are in
// menus-core.js, the actions are the ones the buttons use (ops.js and the views). A menu belongs to one
// object in one cluster, which every function here is given: the cluster in front may be another one.
// Modules that draw objects call these through `hooks`; a node that is drawn with `_menu`, a function that
// answers its list, has that menu wherever it is.
import { $, state, hooks, get, toast, task, targetOf, contextMenu } from './kit.js';
import { rowMenu, selectionFor, inFront, compareDialog, logsFor, shell, attach, forwardDialog, forwardablePorts, restart, scaleDialog, evict, deleteResource, edit } from './ops.js';
import { kindOf, resourceForKind, controllerOf, involved } from './kinds.js';
import { canSnapshot, openSnapshot, canSnapshotProblem, snapshotProblem } from './snapshot.js';
import { mapSupported } from './topology.js';
import { labelFor, toggleFavoriteName } from './clusterui.js';
import { isExpired } from './credentials.js';
import { openExpand } from './volume-expand.js';
import { kindForResource } from './timeline-core.js';
import { filterTimeline } from './timeline.js';
import { showNode } from './capacity.js';
import { tabForCluster } from './tab-target.js';
import { arrange, headingOf, commonItems, linkedItems, eventItems, problemItems, fleetCellItems, buttonItems, labelItems, containerItems, tabItems, entryItems, groupItems, clusterItems } from './menus-core.js';

// Requests of a menu do not end with the page that is in front.
const quick = () => ({ signal: AbortSignal.timeout(20000) });
const read = selected => get('/api/resource', targetOf(selected), quick());

// ---- What the items do -------------------------------------------------------------------------------
// Brings the tab of a cluster to the front, or opens one for it; the tab in front keeps its own cluster.
// It does not wait until the cluster has answered: the tab is in front at once.
function toCluster(context) {
  if (!context || context === state.context) return;
  const tab = tabForCluster(state.tabs, context, state.active);
  Promise.resolve(tab ? hooks.activateTab(tab) : hooks.newClusterTab(context)).catch(error => toast(error.message, true));
}
const front = (context, run) => task(() => inFront(context, run))();
export const copy = task(async (text, said = 'Copied to clipboard.') => { await navigator.clipboard.writeText(typeof text === 'function' ? text() : text); toast(said); });
// The clipboard is asked for while the click still counts, the text follows: a web view refuses it later.
const copyYAML = task(async object => {
  let refused;
  const text = get('/api/yaml', targetOf(object), quick()).then(answer => new Blob([answer.yaml], { type: 'text/plain' })).catch(error => { refused = error; throw error; });
  try { await navigator.clipboard.write([new ClipboardItem({ 'text/plain': text })]); } catch (error) { throw refused || error; }
  toast('YAML copied.');
});
const onlyNamespace = (context, namespace) => front(context, () => hooks.setNamespace(namespace));
const details = (object, options = {}) => front(object.context, () => hooks.showResource(object.item, object.resource, { ...options, context: object.context }));
const openRef = (ref, context) => front(context, () => hooks.showResource({ kind: ref.kind, apiVersion: ref.apiVersion, metadata: { name: ref.name, namespace: ref.namespace || '' } }, resourceForKind(ref.kind, ref.apiVersion || ''), { context }));
const act = {
  copy, copyYAML, onlyNamespace, open: openRef,
  compare: object => front(object.context, () => compareDialog(object)),
  snapshot: object => openSnapshot({ context: object.context, namespace: object.namespace, resource: object.resource, name: object.name }),
  map: object => details(object, { tab: 'map' }),
  timeline: object => front(object.context, () => { filterTimeline(object.name); hooks.openViewIn(object.namespace || '*', 'timeline'); }),
};
// The details of a workload at its Revisions, where the revision to go back to is chosen.
const revisions = object => front(object.context, async () => {
  await hooks.showResource(object.item, object.resource, { context: object.context });
  const section = [...$('#drawer-content').querySelectorAll('details.detail-section')].find(node => node.querySelector('summary span')?.textContent === 'Revisions');
  if (section) { section.open = true; section.querySelector('summary').focus({ preventScroll: true }); section.scrollIntoView({ block: 'start' }); }
});

// ---- Kubernetes objects --------------------------------------------------------------------------------
// The container of a pod that ran before and ended, and the logs of that run.
const lastRun = pod => [...(pod.status?.containerStatuses || []), ...(pod.status?.initContainerStatuses || [])].find(status => status.lastState?.terminated)?.name;
const previousLogs = selected => logsFor(selected, { previous: true, container: lastRun(selected.item) });
const WORKLOADS = ['deployments', 'statefulsets', 'daemonsets'];
// What a list row has beside its kind's own actions.
function moreActions(object) {
  const { resource, item, context, namespace, name } = object;
  const owner = controllerOf(item);
  const template = forwardablePorts({ spec: item.spec?.template?.spec || {} });
  return [
    resource === 'pods' && { icon: '≋', label: 'Previous logs', disabled: !lastRun(item), title: lastRun(item) ? '' : 'No container of this pod ran before', action: () => previousLogs(object) },
    resource === 'pods' && item.spec?.nodeName && { icon: '↗', label: 'Open node', action: () => openRef({ kind: 'Node', name: item.spec.nodeName }, context) },
    resource === 'pods' && owner && { icon: '↗', label: 'Open owner', action: () => openRef({ ...owner, namespace }, context) },
    WORKLOADS.includes(resource) && { icon: '↶', label: 'Roll back…', title: 'Opens the revisions in its details', action: () => revisions(object) },
    ['deployments', 'statefulsets'].includes(resource) && template.length && { icon: '⇄', label: 'Port forward', action: () => forwardDialog(object, { port: template[0].port }) },
    resource === 'nodes' && { icon: '▤', label: 'Show in Capacity', action: () => front(context, () => { showNode(name); hooks.openView('capacity'); }) },
    resource === 'persistentvolumeclaims' && { icon: '⇕', label: 'Expand…', action: task(() => openExpand(context, namespace, name)) },
    resource === 'namespaces' && { icon: '◎', label: 'Show only this namespace', action: () => onlyNamespace(context, name) },
    resource === 'namespaces' && { icon: '⑂', label: 'Topology of this namespace', action: () => front(context, () => hooks.openViewIn(name, 'topology')) },
  ];
}
// The actions of an object known by its name only (a Problems row, a resource of a release): what needs
// the object reads it first.
function actionsByName(object) {
  const { resource, context } = object;
  const reading = run => task(async () => run({ ...object, item: await read(object) }));
  const workload = WORKLOADS.includes(resource);
  return [
    ['pods', ...WORKLOADS, 'replicasets', 'replicationcontrollers', 'jobs'].includes(resource) && { icon: '≋', label: 'Logs', action: reading(logsFor) },
    resource === 'pods' && { icon: '≋', label: 'Previous logs', action: reading(previousLogs) },
    ['deployments', 'statefulsets'].includes(resource) && { icon: '⇕', label: 'Scale', action: reading(selected => inFront(context, () => scaleDialog(selected))) },
    workload && { icon: '↻', label: 'Restart', action: task(() => restart(object)) },
    { icon: '✎', label: 'Edit', edit: true, action: () => front(context, () => edit(object.item, resource, context)) },
    resource === 'pods' && { icon: '⤴', label: 'Evict', danger: true, action: task(() => evict(object)) },
    { icon: '✕', label: 'Delete', danger: true, action: task(() => inFront(context, () => deleteResource(object))) },
  ];
}
// The menu of a Kubernetes object, for every place it is shown in. context: the cluster it is in. cell: the
// table cell under the pointer, whose link gets its own items at the end. details: false in its details.
// before: items of the place itself, after Open details.
export function objectMenu(resource, item, { context, cell, details: open = true, before = [] }) {
  if (resource === 'events') return eventMenu(item, { context });
  const object = selectionFor(item, resource, context);
  const kind = item.kind || kindOf(resource) || resource;
  const known = Boolean(item.metadata?.uid);
  const link = cell?.querySelector('a.link')?._ref;
  const secret = resource === 'secrets' || kind === 'Secret';
  return arrange({
    heading: headingOf({ kind, name: object.name, elsewhere: context === state.context ? '' : labelFor(context) }),
    first: [open && { icon: '☰', label: 'Open details', action: () => details(object) }, ...before],
    own: known ? [...rowMenu(resource, item, { context }), ...moreActions(object)] : actionsByName(object),
    common: commonItems(object, { secret, snapshot: canSnapshot(resource), map: mapSupported(object), timeline: Boolean(kindForResource(resource)) }, act),
    linked: link ? linkedItems(link, context, act) : [],
  });
}
// only(text) filters the list the event is in.
export function eventMenu(item, { context, only }) {
  return eventItems({ reason: item.reason, message: item.message || item.note, target: involved(item) }, context, { ...act, only, details: () => details(selectionFor(item, 'events', context)) });
}

// A Problems row: `problem` names one object, or several pods that fail for one cause (members), or a
// workload with its failing pods (pods). row: what the row's own buttons do.
export function problemMenu(problem, row) {
  const { context } = problem; const several = (problem.members?.length || 1) > 1;
  const object = selectionFor({ metadata: { name: problem.name, namespace: problem.namespace } }, problem.resource, context);
  const cluster = problem.resource === 'cluster';
  const pod = problem.pods?.[0] || (several ? problem.members[0] : null);
  return problemItems({ kind: cluster ? 'Cluster' : kindOf(problem.resource) || problem.resource, name: several ? problem.owner : cluster ? labelFor(context) : problem.name, namespace: problem.namespace, cluster, credentials: Boolean(problem.credentials), several,
    elsewhere: context === state.context || cluster ? '' : labelFor(context), expand: problem.resource === 'persistentvolumeclaims' && problem.id.endsWith('|full') && !several, snapshot: canSnapshotProblem(problem) }, context, {
    ...row, copy, own: cluster || several ? [] : actionsByName(object).filter(item => item && !(pod && item.label === 'Logs')),
    podLogs: pod && (() => task(async () => { const selected = selectionFor({ metadata: { name: pod.name, namespace: pod.namespace } }, 'pods', context); logsFor({ ...selected, item: await read(selected) }); })()), pod: pod?.name,
    open: () => (cluster ? front(context, () => {}) : details(object)), whatChanged: () => front(context, () => row.whatChanged(problem)),
    snapshot: () => snapshotProblem(problem), expand: () => task(() => openExpand(context, problem.namespace, problem.name))(),
  });
}

// A row or card with buttons of its own (an Advisor finding, a rollout, a workload in Rightsizing): what
// they do, as a menu. subject is { kind, name, elsewhere }, more what the menu adds.
function buttonMenu(node, subject, more = []) {
  const buttons = [...node.querySelectorAll('button')].filter(button => button.getClientRects().length && button.textContent.trim().length > 1);
  return buttonItems(subject, buttons.map(button => ({ label: button.textContent.trim(), title: button.title, disabled: button.disabled, danger: button.classList.contains('danger'), action: () => button.click() })), { copy, more });
}
// A cell of Fleet: the object in the cluster of its column. show(release) opens a Helm release there.
function fleetMenu(cell, context, { resource, images, show }) {
  const open = newTab => task(() => {
    if (newTab) hooks.newClusterTab(context).catch(error => toast(error.message, true));
    return inFront(context, () => (show ? show() : hooks.showResource({ kind: cell.kind, metadata: { name: cell.name, namespace: cell.namespace } }, resource, { context })));
  })();
  return fleetCellItems({ ...cell, label: labelFor(context), images }, context, { copy, open, compare: show ? null : () => act.compare({ context, resource, name: cell.name, namespace: cell.namespace }) });
}

Object.assign(hooks, { toCluster, objectMenu, eventMenu, buttonMenu, fleetMenu, copy, onlyNamespace, openRef });

// ---- The page ------------------------------------------------------------------------------------------
const linkMenu = context => node => node._ref && linkedItems(node._ref, context(), act);
// The list in the page that shows this kind, to filter it by a label.
function listOf(selected) {
  const tab = state.tabs.find(item => item.id === state.active);
  return tab?.section === 'resource' && tab.resource === selected.resource ? [...$('#main').querySelectorAll('.table-panel')].find(node => node.filter) : null;
}
function containerMenu({ selected, container, status, init, ephemeral }) {
  return containerItems({ name: container.name, image: container.image, running: Boolean(status?.state?.running), init, previous: Boolean(status?.lastState?.terminated), ports: ephemeral ? [] : (container.ports || []).map(port => port.containerPort) }, {
    copy, logs: previous => logsFor(selected, { container: container.name, previous }), shell: () => shell(selected, container.name), attach: () => attach(selected, container.name), forward: port => forwardDialog(selected, { port }),
  });
}
function setupDetails() {
  const drawer = $('#drawer'); const context = () => state.selected?.context;
  contextMenu(drawer, '*', node => node._menu?.());
  contextMenu(drawer, 'a.link', linkMenu(context));
  contextMenu(drawer, '.chip', node => {
    if (!node._pair) return null;
    const list = node._label && state.selected?.resource ? listOf(state.selected) : null;
    return labelItems(...node._pair, { copy, filter: list && (text => list.filter(text)) });
  });
  contextMenu(drawer, '.annotation', node => [{ icon: '⧉', label: 'Copy value', action: () => copy(node._value) }]);
  contextMenu(drawer, '.container-card', node => containerMenu(node._container));
  contextMenu(drawer, '.drawer-header', () => {
    const { selected } = state;
    if (!selected) return null;
    if (!selected.resource) return [{ icon: '⧉', label: 'Copy name', action: () => copy($('#drawer-name').textContent) }];
    const items = objectMenu(selected.resource, selected.item, { context: selected.context, details: false });
    items.splice(items.findIndex(item => item?.label === 'Copy as kubectl'), 0, { icon: '⧉', label: 'Copy kind/name', action: () => copy(`${selected.item.kind || kindOf(selected.resource) || selected.resource}/${selected.name}`) });
    return items;
  });
}

const dialogOf = node => node.closest('dialog[open]');
// pin: how the place the menu was opened in pins a cluster, when it draws itself again after that.
function clusterMenu(context, { node, pin = name => task(() => toggleFavoriteName(name))() } = {}) {
  const leave = run => (...args) => { dialogOf(node)?.close(); return run(...args); };
  const favorites = Array.isArray(state.preferences.favoriteContexts) ? state.preferences.favoriteContexts : [];
  return clusterItems({ context, label: labelFor(context), front: context === state.context, pinned: favorites.includes(context), expired: isExpired(context), missing: !state.contexts.some(entry => entry.name === context) }, {
    copy, pin, open: leave(name => task(() => hooks.selectContext(name))()), newTab: leave(name => task(() => hooks.newClusterTab(name))()),
    access: leave(name => front(name, () => hooks.showAccess(name))), signIn: leave(name => hooks.signIn(name)),
    manage: leave(() => hooks.openView('clusters')), reload: () => task(() => hooks.reloadContexts())(),
  });
}
function setupShell() {
  contextMenu($('#tabbar'), '.tab', node => {
    const index = state.tabs.findIndex(tab => tab.id === node.dataset.tab); const tab = state.tabs[index];
    if (!tab) return null;
    const others = test => state.tabs.filter((other, at) => other !== tab && test(other, at)).map(other => other.id);
    const bring = run => () => { hooks.activateTab(tab.id)?.catch?.(error => toast(error.message, true)); if (state.active === tab.id) run(); };
    return tabItems({ id: tab.id, context: tab.context, label: labelFor(tab.context), expired: Boolean(tab.context) && isExpired(tab.context) }, { all: state.tabs.length, right: state.tabs.length - index - 1, cluster: state.tabs.filter(other => other.context === tab.context).length }, {
      copy, refresh: bring(() => hooks.refreshView()), switchCluster: bring(() => hooks.openSwitcher()),
      another: ({ context }) => task(() => hooks.newClusterTab(context))(), signIn: context => hooks.signIn(context),
      close: () => hooks.closeTabs([tab.id]), closeOthers: () => hooks.closeTabs(others(() => true), tab.id), closeRight: () => hooks.closeTabs(others((other, at) => at > index), tab.id),
      closeCluster: () => hooks.closeTabs([tab.id, ...others(other => other.context === tab.context)]),
    });
  });
  const openEntry = ({ section, resource, addon }, newTab) => hooks.openEntry(section, resource, { newTab, addon });
  const remove = id => task(() => hooks.removeAddon(state.context, id))();
  contextMenu($('#navigation'), '[data-section]', node => entryItems({ section: node.dataset.section, resource: node.dataset.resource, addon: node.dataset.addon }, { open: openEntry, remove }));
  contextMenu($('#navigation'), '.nav-group', node => [...groupItems({ expand: hooks.openGroups }), ...(node.dataset.addon ? ['-', entryItems({ addon: node.dataset.addon }, { remove }).at(-1)] : [])]);
  contextMenu($('.tool-row'), '[data-section]', node => entryItems({ section: node.dataset.section }, { open: openEntry }));
  // Clusters: the pins, the sidebar's cluster, its name in the status bar, the switcher.
  contextMenu($('#context-favorites'), '[data-name]', node => clusterMenu(node.dataset.name, { node }));
  contextMenu($('.context-control'), '', node => state.context && clusterMenu(state.context, { node }));
  contextMenu($('.status-conn'), '', node => state.context && clusterMenu(state.context, { node }));
  contextMenu($('#switcher-list'), '[data-name]', node => clusterMenu(node.dataset.name, { node, pin: name => [...$('#switcher-list').querySelectorAll('[data-name]')].find(row => row.dataset.name === name)?.querySelector('.switcher-pin').click() }));
}
export function setupMenus() {
  setupShell(); setupDetails();
  const main = $('#main'); const context = () => state.context;
  contextMenu(main, '*', node => node._menu?.());
  contextMenu(main, 'a.link', linkMenu(context));
  contextMenu(main, '.cluster-table tr[data-name]', node => clusterMenu(node.dataset.name, { node, pin: name => [...main.querySelectorAll('.cluster-table tr[data-name]')].find(row => row.dataset.name === name)?.querySelector('input[type="checkbox"]').click() }));
  contextMenu($('#dock-tabs'), '*', node => node._menu?.());
}
