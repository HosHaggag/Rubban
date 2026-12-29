// Right-click menus: where a menu goes and what it holds, from plain data. Nothing here knows which
// cluster is in front: every list is built for an object together with the cluster the object is in.
import { shellArg } from './shell.js';

// menus.js puts them on the page.

// Where a menu goes: { left, top }, and height when it has to scroll inside. No item of it is ever under
// the pointer, and none that deletes beside it. size is { width, height, danger: [from, to] }, danger the
// part of the menu, from its top, that holds what deletes or interrupts.
const GAP = 2; const EDGE = 8; const ROW = 28;
// The top of a menu that stands to the side of the pointer, as low as the window lets it start below y,
// and higher when that puts what deletes level with y. undefined: it does not fit so.
function topBeside(y, { height, danger }, viewport, wanted) {
  const top = Math.min(wanted, viewport.height - EDGE - height);
  const level = at => danger && danger[0] < height && y > at + danger[0] - ROW && y < at + danger[1] + ROW;
  return [top, danger && y - ROW - danger[1]].find(at => at >= EDGE && !level(at));
}
// A menu opened at the pointer: its corner 2 px from it, to the right and below, or to the left where the
// window ends. Without room below it opens above, a row's height away, as the end of a menu is where
// Delete is; without room there either it slides up beside the pointer. Only a window too small for all
// of that makes it scroll, on the larger side.
export function placeMenu(point, size, viewport) {
  const right = point.x + GAP; const left = point.x - GAP - size.width;
  const beside = right + size.width <= viewport.width - EDGE ? right : left >= EDGE ? left : undefined;
  const x = beside ?? Math.max(EDGE, viewport.width - EDGE - size.width);
  const below = viewport.height - EDGE - (point.y + GAP); const above = point.y - ROW - EDGE;
  if (size.height <= below) return { left: x, top: point.y + GAP };
  if (size.height <= above) return { left: x, top: point.y - ROW - size.height };
  const top = beside === undefined ? undefined : topBeside(point.y, size, viewport, point.y + GAP);
  if (top !== undefined) return { left: x, top };
  return below >= above ? { left: x, top: point.y + GAP, height: below } : { left: x, top: EDGE, height: above };
}
// A menu opened by a button (rect): below it, their right edges in line, else above it (a row away when
// it ends with what deletes), else to its side.
// covers: opened with the keyboard for a whole row, which it may lie over, as no click can follow.
const APART = 4;
export function placeAt(rect, size, viewport, covers = false) {
  const x = Math.max(EDGE, Math.min(viewport.width - size.width - EDGE, rect.right - size.width));
  const middle = (rect.top + rect.bottom) / 2;
  const end = size.danger ? Math.min(rect.top - APART, middle - ROW) : rect.top - APART; // of a menu above
  const below = viewport.height - EDGE - (rect.bottom + APART); const above = end - EDGE;
  if (size.height <= below) return { left: x, top: rect.bottom + APART };
  if (size.height <= above) return { left: x, top: end - size.height };
  const left = rect.left - APART - size.width; const right = rect.right + APART;
  const beside = left >= EDGE ? left : right + size.width <= viewport.width - EDGE ? right : undefined;
  const top = beside === undefined ? undefined : topBeside(middle, size, viewport, rect.top);
  if (top !== undefined) return { left: beside, top };
  if (covers) return { left: x, top: EDGE };
  return below >= above ? { left: x, top: rect.bottom + APART, height: below } : { left: x, top: EDGE, height: above };
}

// ---- Lists -----------------------------------------------------------------------------------------
// A column's menu. `column`: { title, sortable, sorted, hideable, resized, chooser }.
export const columnMenu = (column, act) => [
  column.title && { heading: column.title },
  column.sortable && { icon: '▴', label: 'Sort ascending', disabled: column.sorted === 'ascending', action: () => act.sort(false) },
  column.sortable && { icon: '▾', label: 'Sort descending', disabled: column.sorted === 'descending', action: () => act.sort(true) },
  '-',
  column.hideable && { icon: '⊘', label: 'Hide this column', action: act.hide },
  column.resized && { icon: '↔', label: 'Reset width', action: act.reset },
  column.chooser && { icon: '▦', label: 'Columns…', action: act.choose },
];
// The menu of a list where there is no row: `list` is { refresh, filtered, chooser }.
export const listMenu = (list, act) => [
  list.refresh && { icon: '↻', label: 'Refresh', action: act.refresh },
  list.filtered && { icon: '⌫', label: 'Clear filter', action: act.clear },
  list.chooser && { icon: '▦', label: 'Columns…', action: act.choose },
];

// ---- Kubernetes objects ----------------------------------------------------------------------------
// The first line of an object's menu: what it is, and in which cluster when that is not the one in front.
export const headingOf = ({ kind, name, elsewhere = '' }) => ({ heading: kind, name, cluster: elsewhere });

// The order every menu of an object has: its heading, Open details, what its kind can do (`own`, in the
// order given), the common items, then Edit and, last, what deletes or interrupts. `linked` are the items
// of the object the cell under the pointer links to.
export function arrange({ heading, first = [], own = [], common = [], linked = [] }) {
  const items = own.filter(item => item && item !== '-');
  return [heading, ...first, ...items.filter(item => !item.danger && !item.edit), '-', ...common, '-', ...items.filter(item => item.edit && !item.danger), ...items.filter(item => item.danger), ...(linked.length ? ['-', ...linked] : [])];
}

// `object` is { resource, name, namespace, context }. The command to paste into a shell that reads it.
export function kubectlGet({ resource, name, namespace, context }) {
  return ['kubectl', 'get', shellArg(resource, 'kind'), shellArg(name, 'name'), ...(namespace ? ['-n', shellArg(namespace, 'namespace')] : []), shellArg(context, 'context name', { prefix: '--context=' }), '-o', 'yaml'].join(' ');
}

// What every object offers. `can` says what goes for its kind: { secret, snapshot, map, timeline }.
// act: { copy(text, said), copyYAML, onlyNamespace, compare, snapshot, map, timeline }, each given the object.
export const commonItems = (object, can, act) => [
  { icon: '⧉', label: 'Copy name', action: () => act.copy(object.name) },
  object.namespace && { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${object.namespace}/${object.name}`) },
  { icon: '⧉', label: 'Copy as kubectl', title: 'The kubectl command that reads this object', action: () => act.copy(() => kubectlGet(object), 'kubectl command copied.') },
  !can.secret && { icon: '⧉', label: 'Copy YAML', action: () => act.copyYAML(object) },
  object.namespace && { icon: '◎', label: 'Show only this namespace', action: () => act.onlyNamespace(object.context, object.namespace) },
  !can.secret && { icon: '⇆', label: 'Compare…', action: () => act.compare(object) },
  can.snapshot && { icon: '▣', label: 'Snapshot', title: 'Collect status, events, logs and diagnosis into one redacted report to share', action: () => act.snapshot(object) },
  can.map && { icon: '⑂', label: 'Map', title: 'What it is connected to', action: () => act.map(object) },
  can.timeline && { icon: '◷', label: 'Timeline of this object', action: () => act.timeline(object) },
];

// An object in a cluster Rubban knows by an address only, `where`: nothing that would look for it in another.
export const remoteItems = ({ kind, name, namespace }, where, act) => [
  headingOf({ kind, name, elsewhere: where }),
  { icon: '⧉', label: 'Copy name', action: () => act.copy(name) },
  namespace && { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${namespace}/${name}`) },
];

// An object something links to: a cell of a list, an owner, a reference in the details. Only what does
// not change it. `ref` is { kind, name, namespace, apiVersion }, act { open, copy, onlyNamespace }.
export const linkedItems = (ref, context, act) => [
  headingOf(ref),
  { icon: '☰', label: 'Open', action: () => act.open(ref, context) },
  { icon: '⧉', label: 'Copy name', action: () => act.copy(ref.name) },
  ref.kind === 'Namespace' && { icon: '◎', label: 'Show only this namespace', action: () => act.onlyNamespace(context, ref.name) },
];

// An event: `event` is { reason, message, target: { kind, name, … } }. act.only is there in a list that can be filtered.
export const eventItems = (event, context, act) => [
  { heading: 'Event', name: event.reason },
  { icon: '☰', label: 'Open details', action: act.details },
  event.target.name && { icon: '↗', label: 'Open the involved object', action: () => act.open(event.target, context) },
  event.target.name && act.only && { icon: '◎', label: "Show only this object's events", action: () => act.only(`${event.target.kind} ${event.target.name}`) },
  '-',
  event.message && { icon: '⧉', label: 'Copy message', action: () => act.copy(event.message) },
];

// ---- Parts of the details --------------------------------------------------------------------------
export const labelItems = (key, value, act) => [
  { icon: '⧉', label: value ? 'Copy key=value' : 'Copy key', action: () => act.copy(value ? `${key}=${value}` : key) },
  value && { icon: '⧉', label: 'Copy value', action: () => act.copy(value) },
  act.filter && { icon: '◎', label: 'Filter the list by this label', action: () => act.filter(`${key}=${value}`) },
];
// `container` is { name, image, running, init, previous, ports }: previous when an earlier run left logs.
export const containerItems = (container, act) => [
  { heading: 'Container', name: container.name },
  { icon: '≋', label: 'Logs', action: () => act.logs(false) },
  container.previous && { icon: '≋', label: 'Previous logs', action: () => act.logs(true) },
  !container.init && { icon: '›_', label: 'Shell', disabled: !container.running, action: act.shell },
  !container.init && { icon: '⇢', label: 'Attach', disabled: !container.running, action: act.attach },
  ...container.ports.map(port => ({ icon: '⇄', label: `Forward port ${port}…`, disabled: !container.running, action: () => act.forward(port) })),
  '-',
  container.image && { icon: '⧉', label: 'Copy image', action: () => act.copy(container.image) },
  { icon: '⧉', label: 'Copy container name', action: () => act.copy(container.name) },
];

// ---- The window: tabs, the sidebar, clusters, sessions ------------------------------------------------
// `tab` is { id, context, label, expired }, `others` what else is open: { right, cluster, all } counts of
// the tabs to its right, on its cluster (itself included) and in the window. Each act gets the tab.
export const tabItems = (tab, others, act) => [
  { icon: '↻', label: 'Refresh', action: () => act.refresh(tab) },
  tab.context && { icon: '+', label: 'New tab on this cluster', action: () => act.another(tab) },
  { icon: '⇄', label: 'Switch cluster…', action: () => act.switchCluster(tab) },
  tab.context && { icon: '⧉', label: 'Copy cluster name', action: () => act.copy(tab.context) },
  tab.expired && { icon: '⚿', label: 'Sign in again', action: () => act.signIn(tab.context) },
  '-',
  { icon: '×', label: 'Close', action: () => act.close(tab) },
  '-',
  { icon: '', label: 'Close others', disabled: others.all < 2, action: () => act.closeOthers(tab) },
  { icon: '', label: 'Close tabs to the right', disabled: !others.right, action: () => act.closeRight(tab) },
  tab.context && { icon: '', label: "Close this cluster's tabs", disabled: others.cluster < 2, action: () => act.closeCluster(tab) },
];
// A sidebar entry, `addon` set on what an add-on put there.
export const entryItems = (entry, act) => [
  { icon: '☰', label: 'Open', action: () => act.open(entry, false) },
  { icon: '+', label: 'Open in a new tab', action: () => act.open(entry, true) },
  '-',
  entry.addon && { icon: '⊘', label: 'Remove from the sidebar', title: 'Nothing is removed from the cluster', action: () => act.remove(entry.addon) },
];
export const groupItems = act => [
  { icon: '▾', label: 'Expand all', action: () => act.expand(true) },
  { icon: '▸', label: 'Collapse all', action: () => act.expand(false) },
];
// A cluster wherever its name is a button: `cluster` is { context, label, front, pinned, expired, missing }.
export const clusterItems = (cluster, act) => [
  { heading: 'Cluster', name: cluster.label },
  { icon: '☰', label: 'Open in this tab', disabled: cluster.front || cluster.missing, action: () => act.open(cluster.context) },
  { icon: '+', label: 'Open in a new tab', disabled: cluster.missing, action: () => act.newTab(cluster.context) },
  { icon: cluster.pinned ? '☆' : '★', label: cluster.pinned ? 'Unpin' : 'Pin', action: () => act.pin(cluster.context) },
  { icon: '✓', label: 'Check my access', disabled: cluster.missing, action: () => act.access(cluster.context) },
  cluster.expired && { icon: '⚿', label: 'Sign in again', action: () => act.signIn(cluster.context) },
  '-',
  { icon: '⚙', label: 'Manage clusters…', action: act.manage },
  { icon: '⧉', label: 'Copy context name', action: () => act.copy(cluster.context) },
  { icon: '↻', label: 'Reload kubeconfig', action: act.reload },
];
// A session in the dock; `command` is there for logs.
export const sessionItems = (session, act) => [
  { icon: '⧉', label: 'Copy title', action: () => act.copy(session.title) },
  session.command && { icon: '⧉', label: 'Copy as kubectl', action: () => act.copy(session.command, 'kubectl command copied.') },
  '-',
  { icon: '×', label: 'Close', action: act.close },
  '-',
  { icon: '', label: 'Close others', disabled: session.count < 2, action: act.closeOthers },
  { icon: '', label: 'Close all', action: act.closeAll },
];

// ---- Rows that are not one object of the cluster --------------------------------------------------------
// A Problems row. act.own are the actions of the object itself, act.podLogs the logs of the first failing
// pod (act.pod its name) when the row stands for several.
export const problemItems = (problem, context, act) => arrange({
  heading: headingOf(problem),
  first: [
    problem.credentials && { icon: '⚿', label: 'Sign in again', action: act.signIn },
    { icon: '☰', label: problem.cluster ? 'Open cluster' : 'Open details', action: act.open },
    act.podLogs && { icon: '≋', label: 'Logs', title: `Logs of ${act.pod}`, action: act.podLogs },
  ],
  own: [
    problem.expand && { icon: '⇕', label: 'Expand…', action: act.expand },
    ...act.own,
    !problem.cluster && { icon: '◷', label: 'What changed?', title: 'The timeline of the 30 minutes before this problem started', action: act.whatChanged },
    problem.snapshot && { icon: '▣', label: 'Snapshot', action: act.snapshot },
    { icon: '☾', label: 'Snooze 1 h', action: act.snooze },
  ],
  common: [
    { icon: '⧉', label: 'Copy name', action: () => act.copy(problem.cluster ? context : problem.name) },
    problem.namespace && { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${problem.namespace}/${problem.name}`) },
    { icon: '◎', label: 'Show only this cluster', action: () => act.onlyCluster(context) },
  ],
});
// A Timeline entry: `entry` is { title, ref }.
export const timelineItems = (entry, context, act) => [
  headingOf(entry.ref),
  { icon: '☰', label: 'Open object', action: () => act.open(context) },
  { icon: '⧉', label: 'Copy title', action: () => act.copy(entry.title) },
  { icon: '◎', label: 'Show only this object', action: () => act.only(entry.ref.name) },
];
// An application of the Applications page: workloads that belong together, no object of its own.
export const applicationItems = (app, context, act) => [
  { heading: 'Application', name: app.name },
  { icon: '☰', label: 'Open details', action: act.open },
  '-',
  { icon: '⧉', label: 'Copy name', action: () => act.copy(app.name) },
  app.namespace && { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${app.namespace}/${app.name}`) },
  app.namespace && { icon: '◎', label: 'Show only this namespace', action: () => act.onlyNamespace(context, app.namespace) },
];
// A port forward, as the server lists it, with the cluster it goes to.
const FORWARDED = { services: 'Service', pods: 'Pod', deployments: 'Deployment', statefulsets: 'StatefulSet' };
export const forwardItems = (forward, context, act) => {
  const kind = FORWARDED[forward.resource]; const ready = forward.status === 'ready';
  return [
    headingOf({ kind: 'Port forward', name: forward.name, elsewhere: forward.elsewhere }),
    { icon: '↗', label: 'Open in browser', disabled: !ready, action: () => act.open('http') },
    { icon: '↗', label: 'Open with HTTPS', disabled: !ready, action: () => act.open('https') },
    kind && { icon: '☰', label: `Open the ${kind}`, action: () => act.target({ kind, name: forward.name, namespace: forward.namespace }, context) },
    { icon: '↻', label: 'Restart', action: act.restart },
    '-',
    forward.localPort && { icon: '⧉', label: 'Copy address', action: () => act.copy(`http://localhost:${forward.localPort}`) },
    forward.localPort && { icon: '⧉', label: 'Copy local port', action: () => act.copy(String(forward.localPort)) },
    '-',
    { icon: '■', label: 'Stop', danger: true, action: act.stop },
  ];
};
// A Helm release; act.own is what can be done with it (Upgrade, Rollback, Uninstall).
export const releaseItems = (release, context, act) => arrange({
  heading: { heading: 'Helm release', name: release.name },
  first: [{ icon: '☰', label: 'Details', action: act.details }],
  own: act.own,
  common: [
    { icon: '⧉', label: 'Copy name', action: () => act.copy(release.name) },
    { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${release.namespace}/${release.name}`) },
    { icon: '◎', label: 'Show only this namespace', action: () => act.onlyNamespace(context, release.namespace) },
  ],
});
// A cell of Fleet: one object in one cluster. `cell` is { kind, name, namespace, label, images }.
export const fleetCellItems = (cell, context, act) => [
  headingOf({ kind: cell.kind, name: cell.name, elsewhere: cell.label }),
  { icon: '☰', label: `Open in ${cell.label}`, action: () => act.open(false) },
  { icon: '+', label: 'Open in a new tab', action: () => act.open(true) },
  act.compare && { icon: '⇆', label: 'Compare with…', action: act.compare },
  '-',
  { icon: '⧉', label: 'Copy name', action: () => act.copy(cell.name) },
  cell.namespace && { icon: '⧉', label: 'Copy namespace/name', action: () => act.copy(`${cell.namespace}/${cell.name}`) },
  cell.images?.length && { icon: '⧉', label: 'Copy image tags', action: () => act.copy(cell.images.join('\n')) },
];
// The head of a cluster's column in Fleet.
export const fleetHeadItems = (cluster, act) => [
  { heading: 'Cluster', name: cluster.label },
  { icon: '+', label: 'Open cluster in a new tab', action: () => act.newTab(cluster.context) },
  cluster.expired && { icon: '⚿', label: 'Sign in again', action: () => act.signIn(cluster.context) },
  { icon: '⧉', label: 'Copy context name', action: () => act.copy(cluster.context) },
  '-',
  { icon: '⊘', label: 'Remove from the matrix', action: () => act.remove(cluster.context) },
];
// A namespace's card on Topology.
export const namespaceItems = (namespace, context, act) => [
  { heading: 'Namespace', name: namespace },
  { icon: '⑂', label: 'Map it', action: act.map },
  { icon: '◎', label: 'Show only this namespace', action: () => act.onlyNamespace(context, namespace) },
  { icon: '☰', label: 'Open namespace details', action: () => act.open({ kind: 'Namespace', name: namespace }, context) },
  '-',
  { icon: '⧉', label: 'Copy name', action: () => act.copy(namespace) },
];
// What a row or card offers as buttons, as a menu: `buttons` are { label, disabled, danger, action }.
export const buttonItems = (subject, buttons, act) => arrange({ heading: headingOf(subject), own: buttons, common: [...(act.more || []), { icon: '⧉', label: 'Copy name', action: () => act.copy(subject.name) }] });
