// Add-ons without the page around them, so Node can test it (addons-core.test.mjs): what a cluster's
// sidebar shows of the catalog, the lists of the Add-ons page, what its buttons save, and the words.
//
//   catalog  GET /api/addons/catalog: every product Rubban knows, in the order it is shown
//   choice   what the user chose for one cluster (preferences.json, addonsByContext)
//   served   the kinds of the catalog's API groups this cluster serves: [{ name, group, kind }]
//   scan     GET /api/addons: what was found in the cluster

const PREFERENCE = 'addonsByContext';
const LISTS = ['added', 'removed', 'seen'];
export const ADDONS_TITLE = 'Add-ons';
// Both were in every sidebar before there were add-ons.
const BEFORE = ['argocd', 'rabbitmq'];

// ---- The choice of a cluster ---------------------------------------------------------------------
// known: the user, or the first scan, has written something down for this cluster.
export function choiceOf(preferences, context) {
  const entry = preferences?.[PREFERENCE]?.[context];
  const known = Boolean(entry) && typeof entry === 'object';
  return Object.fromEntries([['known', known], ...LISTS.map(list => [list, known && Array.isArray(entry[list]) ? entry[list] : []])]);
}
const change = (context, list, value) => ({ path: [PREFERENCE, context, list], value });
const withIds = (list, ids) => [...new Set([...list, ...ids])];
const without = (list, ids) => list.filter(id => !ids.includes(id));

// What savePreferences writes. An add-on that is added is no longer one the user removed, and the
// other way round.
export const addChanges = (choice, context, ids) => [
  change(context, 'added', withIds(choice.added, ids)),
  ...(choice.removed.some(id => ids.includes(id)) ? [change(context, 'removed', without(choice.removed, ids))] : []),
];
export const removeChanges = (choice, context, id) => [
  change(context, 'added', without(choice.added, [id])),
  change(context, 'removed', withIds(choice.removed, [id])),
];
export const seenChanges = (choice, context, ids) => [change(context, 'seen', withIds(choice.seen, ids))];

// The add-ons to put in the sidebar of a cluster that is new to add-ons: the two that always were there.
// A cluster stays new (`open`) until a look at it was complete, so that one that could not read the
// Services on the first day does not take RabbitMQ away for good; what the user said about either counts.
const saidAbout = choice => new Set(LISTS.flatMap(list => choice[list]));
export const addedBefore = (choice, scan, open = !choice.known) => (open ? BEFORE.filter(id => scan?.found?.[id] && !saidAbout(choice).has(id)) : []);
// The clusters that are still new, after a scan of one of them and what was added by it.
export function openAfter(clusters, context, choice, scan) {
  const others = clusters.filter(name => name !== context);
  return scan.partial || addedBefore(choice, scan, true).length ? [...others, context] : others;
}

// ---- Kinds ---------------------------------------------------------------------------------------
const listable = resource => !resource.verbs || resource.verbs.includes('list');
// The part of the cluster's discovery the catalog is about, small enough to remember.
export function servedKinds(catalog, discovery) {
  const groups = new Set(catalog.flatMap(addon => addon.resources.map(resource => resource.group)));
  return discovery.filter(resource => resource.group && groups.has(resource.group) && !resource.name.includes('/') && listable(resource))
    .map(({ name, group, kind }) => ({ name, group, kind }));
}
// The kinds of one add-on the cluster serves: [{ title, resource }], in catalog order. A whole group
// (Gatekeeper's constraints) is one entry per kind.
export function kindsOf(addon, served) {
  return addon.resources.flatMap(({ title, name, group, allOfGroup }) => served
    .filter(kind => kind.group === group && (allOfGroup || kind.name === name))
    .map(kind => ({ title: allOfGroup ? kind.kind : title, resource: `${kind.name}.${kind.group}` }))
    .sort((a, b) => a.title.localeCompare(b.title)));
}

// ---- Views ---------------------------------------------------------------------------------------
// Consoles that are a detail of the add-on's own page.
const ON_OVERVIEW_ONLY = new Set(['seaweedfs/master']);
const has = (text, name) => text.toLowerCase().includes(name.toLowerCase());
const titled = (addon, title) => (has(title, addon.name) ? title : `${addon.name} ${title}`);

// "Admin dashboard" says nothing without the product; "Prometheus" and "Longhorn UI" do.
const generic = (addon, item) => /^[A-Z][a-z]+( [a-z]+)+$/.test(item.title) && !has(addon.name, item.title.split(' ')[0]);
const lowerFirst = text => text[0].toLowerCase() + text.slice(1);
// A console by the name of its product: "Prometheus", "SeaweedFS admin dashboard".
export const consoleName = (addon, item) => (generic(addon, item) ? `${addon.name} ${lowerFirst(item.title)}` : item.title);

const PAGES = {
  argocd: { title: 'Manage', section: 'argocd', tabTitle: 'Argo CD · Manage' },
  rabbitmq: { title: 'Console', section: 'rabbitmq', tabTitle: 'RabbitMQ' },
};
// The view an add-on starts with. A tab says "SeaweedFS", never only "Overview", and "External Secrets ·
// Overview" where a kind has the name of the product.
export const mainView = addon => ({ ...(PAGES[addon.id] || { title: 'Overview', section: 'addon', resource: addon.id, tabTitle: addon.resources.some(kind => kind.title === addon.name) ? `${addon.name} · Overview` : addon.name }), icon: addon.icon, addon: addon.id });
export const consoleView = (addon, item) => {
  const name = consoleName(addon, item);
  return { title: item.title === addon.name ? 'Console' : item.title, section: 'console', resource: `${addon.id}/${item.id}`, tabTitle: name === addon.name ? `${name} console` : name, icon: addon.icon, addon: addon.id };
};
const kindView = (addon, { title, resource }) => ({ title, section: 'resource', resource, tabTitle: titled(addon, title), icon: addon.icon, addon: addon.id });
// Everything an add-on has to open: its page, its consoles, its kinds. A tab of one is under Add-ons.
export const viewsOf = (addon, served) => [mainView(addon), ...addon.consoles.map(item => consoleView(addon, item)), ...kindsOf(addon, served).map(kind => kindView(addon, kind))]
  .map(view => ({ ...view, crumbs: [ADDONS_TITLE] }));
const inSidebar = view => !(view.section === 'console' && ON_OVERVIEW_ONLY.has(view.resource));

// The Add-ons group of the sidebar: one entry for an add-on with one thing to show, a group for one with
// more, then the page with all of them.
export function sidebarNodes(catalog, choice, served) {
  const nodes = catalog.filter(addon => choice.added.includes(addon.id)).map(addon => {
    const views = viewsOf(addon, served).filter(inSidebar);
    return views.length === 1 ? { ...views[0], title: addon.name } : { id: `addon:${addon.id}`, title: addon.name, icon: addon.icon, addon: addon.id, children: views };
  });
  return [...nodes, { title: 'All add-ons', section: 'addons', tabTitle: ADDONS_TITLE, icon: 'extensions', crumbs: [] }];
}

// The views of the add-ons that were found and are not in the sidebar, for the command palette.
export function viewsNotAdded(catalog, choice, served, scan) {
  return catalog.filter(addon => scan?.found?.[addon.id] && !choice.added.includes(addon.id))
    .flatMap(addon => viewsOf(addon, served).filter(inSidebar).map(view => ({ ...view, trail: [{ title: `${addon.name} · not in the sidebar`, icon: addon.icon }] })));
}

const sameView = (a, b) => a.section === b.section && (a.resource || '') === (b.resource || '');
// The add-on a tab shows a view of, or null. A kind also has its place under Custom Resources, which
// has nothing to do with add-ons: there the tab's trail decides (before 0.15 it began with "Argo CD").
export function addonOfTab(catalog, tab) {
  if (tab.section === 'argocd' || tab.section === 'rabbitmq') return catalog.find(addon => addon.id === tab.section) || null;
  if (tab.section === 'addon' || tab.section === 'console') return catalog.find(addon => addon.id === String(tab.resource || '').split('/')[0]) || null;
  if (tab.section !== 'resource' || ![ADDONS_TITLE, 'Argo CD'].includes(tab.trail?.[0])) return null;
  const [name, ...group] = String(tab.resource).split('.');
  return catalog.find(addon => addon.resources.some(resource => resource.group === group.join('.') && (resource.allOfGroup || resource.name === name))) || null;
}
// Its title and icon, for a tab of an add-on the sidebar does not have.
export function viewOfTab(catalog, tab) {
  const addon = addonOfTab(catalog, tab);
  return addon ? viewsOf(addon, []).find(view => sameView(view, tab)) || { icon: addon.icon, crumbs: [ADDONS_TITLE] } : null;
}

// The title of a list in the middle of a sentence ("Filter deployments…"), with names as they are written.
export function inSentence(title, catalog) {
  const name = catalog.map(addon => addon.name).filter(text => title.startsWith(text)).sort((a, b) => b.length - a.length)[0] || '';
  return name + title.slice(name.length).toLowerCase();
}

// ---- Found in the cluster --------------------------------------------------------------------------
// Found, and the user has not said anything about it yet: what the badge and the hint count.
export function news(catalog, choice, scan) {
  const about = saidAbout(choice);
  return catalog.filter(addon => scan?.found?.[addon.id] && !about.has(addon.id));
}
export const newsText = count => `${count} add-on${count === 1 ? '' : 's'} found in this cluster and not in the sidebar`;

// "Argo CD, RabbitMQ, SeaweedFS and 5 more".
export function namesText(names, most = 3) {
  const shown = names.length <= most + 1 ? names : [...names.slice(0, most), `${names.length - most} more`];
  return shown.length < 2 ? shown.join('') : `${shown.slice(0, -1).join(', ')} and ${shown.at(-1)}`;
}
export function hintText(addons) {
  const names = namesText(addons.map(addon => addon.name));
  return addons.length === 1 ? `Rubban has a page for ${names}, which runs in this cluster.` : `Rubban has pages for ${names} that run in this cluster.`;
}

// What an add-on puts in the sidebar: "Overview, admin dashboard, 3 kinds". In a cluster that runs it the
// kinds are the ones it serves, elsewhere the ones the product can have.
export function addsText(addon, served, found) {
  const consoles = addon.consoles.filter(item => inSidebar(consoleView(addon, item)));
  const kinds = found ? kindsOf(addon, served).length : addon.resources.length;
  return [mainView(addon).title, ...consoles.map(item => (item.title === addon.name ? 'console' : generic(addon, item) ? lowerFirst(item.title) : item.title)), kinds ? `${kinds} kind${kinds === 1 ? '' : 's'}` : ''].filter(Boolean).join(', ');
}

// ---- The Add-ons page ------------------------------------------------------------------------------
// The rows of the page in their groups. removed: the user took it out before, so Add all leaves it.
export function pageLists(catalog, choice, scan) {
  const found = []; const added = []; const rest = [];
  for (const addon of catalog) {
    const row = { addon, found: scan?.found?.[addon.id] || null, removed: choice.removed.includes(addon.id) };
    (choice.added.includes(addon.id) ? added : row.found ? found : rest).push(row);
  }
  const categories = [...new Set(rest.map(row => row.addon.category))].map(name => ({ name, rows: rest.filter(row => row.addon.category === name) }));
  return { found, added, categories, addAll: found.filter(row => !row.removed).map(row => row.addon.id) };
}

// Whether a row stays when the user types: by name, category, summary and the names of its kinds.
export function matchesFilter(addon, text) {
  const all = [addon.name, addon.id, addon.category, addon.summary, ...addon.resources.flatMap(resource => [resource.title, resource.group]), ...addon.consoles.map(item => item.title)].join(' ').toLowerCase();
  return text.toLowerCase().split(/\s+/).every(word => all.includes(word));
}

// Where Rubban could not look, "not found" would say too much.
export const notFoundText = scan => (scan?.partial ? 'Not found where Rubban could look' : 'Not found in this cluster');
export const foundText = found => [...found.evidence, found.version ? `version ${found.version}` : ''].filter(Boolean).join(' · ');

// ---- Actions ---------------------------------------------------------------------------------------
// A field of an object: "spec.suspend", "metadata.annotations[autoscaling.keda.sh/paused]".
function fieldOf(item, path) {
  let value = item;
  for (const [, inBrackets, plain] of path.matchAll(/\[([^\]]+)\]|([^.[\]]+)/g)) value = value?.[inBrackets ?? plain];
  return value;
}
// Whether an action fits the object as it is: "" always, "field=value", or "!field=value" for not.
export function whenHolds(when, item) {
  if (!when) return true;
  const not = when.startsWith('!'); const text = not ? when.slice(1) : when;
  const at = text.indexOf('=');
  const value = fieldOf(item, text.slice(0, at));
  return (value !== undefined && value !== null && String(value) === text.slice(at + 1)) !== not;
}
// The catalog's actions for one object, of whatever add-on has the kind, in the sidebar or not.
export const actionsFor = (catalog, resource, item) => catalog.flatMap(addon => addon.actions
  .filter(action => action.resource === resource && whenHolds(action.when, item)).map(action => ({ addon: addon.id, action })));

// ---- The Overview of an add-on ----------------------------------------------------------------------
export const WORKLOAD_RESOURCE = { Deployment: 'deployments', StatefulSet: 'statefulsets', DaemonSet: 'daemonsets' };
// Its Services: those the scan names as evidence, and those whose selector fits the pods of its workloads.
export function servicesOf(services, workloads, evidence = []) {
  return services.filter(service => {
    if (evidence.includes(`Service ${service.metadata.name} in ${service.metadata.namespace}`)) return true;
    const selector = Object.entries(service.spec?.selector || {});
    return selector.length && workloads.some(workload => workload.metadata.namespace === service.metadata.namespace
      && selector.every(([key, value]) => workload.spec?.template?.metadata?.labels?.[key] === value));
  });
}
export const serviceAddress = (service, port) => `${service.metadata.name}.${service.metadata.namespace}:${port.port}`;

// ---- Consoles in the browser --------------------------------------------------------------------------
// A port forward to the console that runs already and still goes to the cluster it was started for.
export const forwardTo = (forwards, { context, namespace, service, port }) => forwards.find(forward => forward.context === context && forward.namespace === namespace
  && forward.resource === 'services' && forward.name === service && Number(forward.remotePort) === Number(port)
  && forward.status !== 'error' && !forward.serverChanged && !forward.embedPort) || null;
export const consoleURL = (instance, localPort) => `${instance.scheme === 'https' ? 'https' : 'http'}://localhost:${localPort}${instance.path || '/'}`;
