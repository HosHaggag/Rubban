// Add-ons: Rubban's support for products that run in a cluster (Argo CD, RabbitMQ, SeaweedFS …). What
// they are comes from the server's catalog; which of them a cluster's sidebar shows is the user's choice
// (preferences.json, by cluster); what the cluster runs is the server's scan, read once when a cluster is
// opened. Here are the Add-ons page, an add-on's Overview and consoles, the line above a view whose
// add-on is not in the sidebar, the hint on the cluster overview and the catalog's row actions. The
// sidebar and the palette use the catalog, the choice and the kinds the cluster serves, never the scan's
// answer: they do not wait for it. The lists and the words are in addons-core.js.
import { $, state, hooks, el, button, badge, actions, link, loading, page, empty, table, toast, task, api, get, post, readStore, writeStore, displayError, liveStamp, age, confirmAction, copyButton } from './kit.js';
import { savePreferences } from './prefs.js';
import { placeNodes } from './redraw.js';
import { workloadState } from './health.js';
import { explainError } from './errors.js';
import { consolePage, closeConsolesOf } from './consoles.js';
import { sourceOf } from './consoles-core.js';
import { seaweedPage } from './addon-seaweedfs.js';
import * as core from './addons-core.js';

const SERVED = 'rubban.addons.served'; // cluster → the kinds of its add-ons, for the sidebar before the cluster has answered
const OPEN = 'rubban.addons.open'; // clusters no look has seen all of yet, see core.addedBefore
const { ADDONS_TITLE } = core;

let shell = null; // what app.js lends: { cacheOf, drawSidebar, openGroup, icon, liveList, rowMenu }
export function setupAddons(lent) { shell = lent; }

const catalog = () => state.addonCatalog;
const addonOf = id => catalog().find(addon => addon.id === id);
const choice = (context = state.context) => core.choiceOf(state.preferences, context);
// { scan, error, reading } of a cluster.
// (namespace: the one it was asked with)
const lookOf = context => shell.cacheOf(context).addons || {};

// The kinds the cluster serves; until it has answered, the ones it served the last time.
function served(context) {
  const { discovery } = shell.cacheOf(context);
  return discovery.length ? core.servedKinds(catalog(), discovery) : readStore(SERVED, {})[context] || [];
}
// Called when a cluster's discovery arrives, and when the sidebar has another add-on.
export function rememberKinds(context) {
  if (!shell.cacheOf(context).discovery.length) return;
  const { added } = choice(context);
  const groups = new Set(catalog().filter(addon => added.includes(addon.id)).flatMap(addon => addon.resources.map(kind => kind.group)));
  const kinds = served(context).filter(kind => groups.has(kind.group));
  const all = readStore(SERVED, {});
  if (JSON.stringify(all[context] || []) === JSON.stringify(kinds)) return;
  const { [context]: _old, ...others } = all;
  writeStore(SERVED, kinds.length ? { ...others, [context]: kinds } : others);
}

// ---- What pages follow -----------------------------------------------------------------------------
// The parts of a page that show the choice or the scan are drawn again when either changes.
const followers = new Set();
function follow(draw, signal) { followers.add(draw); signal.addEventListener('abort', () => followers.delete(draw), { once: true }); }
let sidebarShows = '';
function changed(context, { asked = false } = {}) {
  for (const draw of [...followers]) draw();
  if (context !== state.context) return;
  const shows = JSON.stringify([context, core.sidebarNodes(catalog(), choice(), served(context)), badgeCount()]);
  if (shows === sidebarShows) return;
  sidebarShows = shows;
  askedFor ||= asked;
  shell.drawSidebar();
}

// ---- The sidebar and the palette ---------------------------------------------------------------------
let drawn = null; // { context, nodes } of the sidebar as it is
let askedFor = false; // the user changed the sidebar just now
let waiting = false;
const pointerInSidebar = () => $('#navigation').matches(':hover');
function whenPointerLeaves(then) { if (pointerInSidebar()) $('#navigation').addEventListener('pointerleave', then, { once: true }); else then(); }
// The children of the Add-ons group. An entry that comes or goes without the user asking for it (the
// first look at a cluster, its kinds) waits while the pointer is in the sidebar, so that nothing moves
// under it.
export function sidebarChildren(context) {
  const nodes = core.sidebarNodes(catalog(), choice(context), served(context));
  if (!askedFor && drawn?.context === context && pointerInSidebar() && JSON.stringify(nodes) !== JSON.stringify(drawn.nodes)) {
    if (!waiting) { waiting = true; whenPointerLeaves(() => { waiting = false; shell.drawSidebar(); }); }
    return drawn.nodes;
  }
  askedFor = false;
  drawn = { context, nodes };
  return nodes;
}
export const addonNodes = () => core.sidebarNodes(catalog(), choice(), served(state.context));
// What was found and is neither in the sidebar nor looked at yet.
export const badgeCount = () => (state.context ? core.news(catalog(), choice(), lookOf(state.context).scan).length : 0);
export const badgeText = core.newsText;
export const otherViews = () => (state.context ? core.viewsNotAdded(catalog(), choice(), served(state.context), lookOf(state.context).scan) : []);
export const addonView = tab => core.viewOfTab(catalog(), tab);
// What allNav() remembers its list by.
export const navKey = () => [catalog(), state.preferences, state.context, state.context && lookOf(state.context).scan];
export const titleInSentence = title => core.inSentence(title, catalog());

// ---- The scan ------------------------------------------------------------------------------------------
const again = new Set(); // clusters to look at anew, whatever the server remembers
export const lookAgainAt = context => again.add(context);
// A sign-in that may not list all namespaces is looked for in the one the user is in.
const scanNamespace = context => (state.context === context && state.namespace !== '*' ? state.namespace : state.contexts.find(item => item.name === context)?.namespace);

// Whether Argo CD and RabbitMQ still go into the sidebar by themselves.
const isOpen = context => !choice(context).known || readStore(OPEN, []).includes(context);
const KEEP_LOOKING_MS = 5 * 60_000; // a cluster that never answers in full is not asked for ever
// A page is drawn: a sign-in that is limited to namespaces may see in this one what it could not before.
export function lookHere(context, retry) {
  const { scan, namespace, reading } = lookOf(context);
  if (scan?.partial && !reading && isOpen(context) && scanNamespace(context) !== namespace) readAddons(context, { retry });
}

export async function readAddons(context, { signal = state.contextAbort?.signal, refresh = false, retry, until = Date.now() + KEEP_LOOKING_MS } = {}) {
  const cache = shell.cacheOf(context); const turn = cache.addonsTurn = {}; // a later look takes over
  const fresh = again.delete(context) || refresh;
  cache.addons = { ...cache.addons, reading: true };
  for (const draw of [...followers]) draw();
  try {
    const namespace = scanNamespace(context);
    const scan = await get('/api/addons', { context, namespace, refresh: fresh ? 1 : undefined }, { signal });
    if (cache.addonsTurn !== turn) return;
    if (isOpen(context)) {
      if (core.addedBefore(choice(context), scan, true).length) await keepBefore(context, scan);
      const open = readStore(OPEN, []); const left = core.openAfter(open, context, choice(context), scan);
      if (left.length !== open.length) writeStore(OPEN, left.length ? left : null);
      if (scan.unread && Date.now() < until) retry?.failed('addons', () => readAddons(context, { signal, retry, until }));
    }
    cache.addons = { scan, namespace, reading: false };
  } catch (error) {
    if (cache.addonsTurn !== turn) return;
    cache.addons = { ...cache.addons, reading: false, error: signal?.aborted ? undefined : error };
    if (!signal?.aborted) retry?.failed('addons', () => readAddons(context, { signal, retry, refresh: fresh }), error);
  }
  changed(context);
}
// Argo CD and RabbitMQ were in every sidebar before there were add-ons: they stay in that of a cluster
// that runs them. The preferences are read again first, as the choice may be another window's by now.
async function keepBefore(context, scan) {
  try {
    await savePreferences(() => { const now = choice(context); return core.addChanges(now, context, core.addedBefore(now, scan, true)); });
    rememberKinds(context);
    if (context === state.context) whenPointerLeaves(() => shell.openGroup('addons'));
  } catch { /* They are offered like any other add-on, then. */ }
}

const lookAgainButton = context => button('↻ Look again', task(() => readAddons(context, { refresh: true })), 'compact');

// ---- Add and remove --------------------------------------------------------------------------------------
async function save(context, changes) {
  await savePreferences(() => changes(choice(context)));
  rememberKinds(context);
}
export async function addAddons(context, ids) {
  const first = !choice(context).added.length;
  await save(context, now => core.addChanges(now, context, ids));
  if (first && context === state.context) shell.openGroup('addons');
  changed(context, { asked: true });
}
export const addAddon = (context, id) => addAddons(context, [id]);
// Its consoles that no tab shows close with it, and the port forwards that were started for them.
export async function removeAddon(context, id) {
  await save(context, now => core.removeChanges(now, context, id));
  const open = view => state.tabs.some(tab => tab.context === context && tab.section === view.section && (tab.resource || '') === (view.resource || ''));
  for (const view of core.viewsOf(addonOf(id), [])) if (['console', 'rabbitmq'].includes(view.section) && !open(view)) closeConsolesOf({ context, id: view.resource || view.section });
  for (const [forward, owner] of [...forwards]) if (owner.context === context && owner.addon === id && !open({ section: 'console', resource: owner.console })) {
    forwards.delete(forward);
    api(`/api/forwards/${encodeURIComponent(forward)}`, { method: 'DELETE' }).catch(() => { /* It is stopped already. */ }).finally(() => hooks.forwardsChanged?.());
  }
  changed(context, { asked: true });
}
const markSeen = (context, ids) => save(context, now => core.seenChanges(now, context, ids)).then(() => changed(context));

// ---- The Add-ons page ---------------------------------------------------------------------------------------
const documentation = addon => { const node = button('Documentation', () => hooks.openExternal(addon.docs), 'quiet compact'); node.title = addon.docs; node.setAttribute('aria-label', `${addon.name} documentation`); return node; };
const named = (label, addon, action, className = 'compact') => { const node = button(label, action, className); node.setAttribute('aria-label', `${label} ${addon.name}`); return node; };
const open = view => hooks.openView(view.section, view.resource, view.tabTitle);

// A line of these pages: an icon, a name with a mark, what it is, and its buttons.
function row(icon, name, texts, buttons, mark) {
  return el('div', { class: 'addon-row' }, shell.icon(icon, 'ui-svg addon-icon'),
    el('div', { class: 'addon-text' }, el('div', { class: 'addon-name' }, el('strong', { text: name }), mark), texts.filter(Boolean).map((text, index) => el('p', { class: index ? 'addon-more' : '', text }))),
    el('div', { class: 'addon-buttons' }, buttons));
}

export function addonsPage() {
  const signal = state.pageAbort.signal; const { context } = state;
  const lookAgain = button('↻ Look again', () => readAddons(context, { refresh: true }), 'compact');
  const root = page(ADDONS_TITLE, 'An add-on puts a product’s pages, consoles and kinds in this cluster’s sidebar. Nothing is installed in the cluster or removed from it.', actions(lookAgain));
  const filter = el('input', { type: 'search', class: 'table-search', placeholder: 'Filter add-ons…', 'aria-label': 'Filter add-ons', oninput: () => draw() });
  const notes = el('div');
  const groups = el('div', { class: 'addon-groups' });
  root.classList.add('addons-page');
  root.append(el('div', { class: 'addon-filter' }, filter, el('span', { class: 'muted', role: 'status' })), notes, groups);
  const status = root.querySelector('.addon-filter [role=status]');

  // The rows and the groups stay in the page while add-ons go from one group to the other: the scroll
  // position is kept, and a click half made.
  const rows = new Map(); const boxes = new Map();
  function rowOf(item, group) {
    const { addon, found, removed } = item; const { scan } = lookOf(context);
    const adds = `Adds ${core.addsText(addon, served(context), found)}`;
    const texts = [addon.summary, ...(found ? [`Found: ${core.foundText(found)}`, adds] : [[scan ? core.notFoundText(scan) : '', adds].filter(Boolean).join(' · ')])];
    const shows = JSON.stringify([group, texts, removed]);
    const before = rows.get(addon.id);
    if (before?.shows === shows) return before.node;
    const buttons = group === 'added'
      ? [named('Open', addon, () => open(core.mainView(addon))), named('Remove', addon, move(() => removeAddon(context, addon.id), addon.id)), documentation(addon)]
      : [named('Add', addon, move(() => addAddon(context, addon.id), addon.id), group === 'found' && !removed ? 'primary compact' : 'compact'), documentation(addon)];
    const node = row(addon.icon, addon.name, texts, buttons, group === 'found' && removed ? badge('Removed by you') : null);
    node.dataset.addon = addon.id;
    rows.set(addon.id, { node, shows });
    return node;
  }
  // The keyboard goes with the row to where it is now.
  const move = (act, id) => task(async () => { await act(); rows.get(id)?.node.querySelector('button')?.focus({ preventScroll: true }); });
  function boxOf(id, title, className = '') {
    if (!boxes.has(id)) { const extra = el('div'); const list = el('div', { class: 'addon-list' }); boxes.set(id, { extra, list, node: el('section', { class: className }, el('div', { class: 'section-label' }, el(className === 'addon-category' ? 'h3' : 'h2', { text: title }), extra), list) }); }
    return boxes.get(id);
  }
  const addAll = el('button', { type: 'button', class: 'compact' });
  let addAllIds = [];
  addAll.addEventListener('click', task(async () => { const [first] = addAllIds; await addAddons(context, addAllIds); rows.get(first)?.node.querySelector('button')?.focus({ preventScroll: true }); }));

  let listed = [];
  let notesShow = '';
  function draw() {
    const { scan, error, reading } = lookOf(context);
    lookAgain.disabled = Boolean(reading);
    status.textContent = reading && scan ? 'Looking at this cluster again…' : '';
    const said = JSON.stringify([scan?.notes, error?.message]);
    if (said !== notesShow) {
      notesShow = said;
      const text = [...(error ? [`Rubban could not look at what this cluster runs. ${explainError(error, { context: hooks.labelFor(context) }).text}`] : scan?.notes || [])];
      notes.replaceChildren(...(text.length ? [el('div', { class: 'callout warn addon-note' }, el('div', {}, text.map(line => el('p', { text: line }))), lookAgainButton(context))] : []));
    }
    const text = filter.value.trim();
    const lists = core.pageLists(catalog().filter(addon => !text || core.matchesFilter(addon, text)), choice(context), scan);
    if (scan) listed = Object.keys(scan.found);
    addAllIds = lists.addAll;
    const shown = [];
    const put = (id, title, items, className, nothing) => {
      if (!items.length && !nothing) return;
      const box = boxOf(id, title, className);
      placeNodes(box.list, items.length ? items.map(item => rowOf(item, id === 'added' || id === 'found' ? id : 'rest')) : [nothing]);
      if (id === 'found') placeNodes(box.extra, lists.addAll.length > 1 ? [addAll] : []);
      shown.push(box.node);
    };
    addAll.textContent = `Add all ${lists.addAll.length}`;
    const first = !scan && !error;
    const nothing = first ? loading('Looking at what this cluster runs…') : text || error ? null
      : el('p', { class: 'list-note', text: lists.added.some(item => item.found) ? 'Everything Rubban found is in the sidebar.' : 'Rubban found none of the products it knows. You can add one all the same.' });
    put('found', 'Found in this cluster', lists.found, '', nothing);
    put('added', 'Added', lists.added);
    // The rest waits for the first look, which may still take a row out of it.
    if (!first && lists.categories.length) {
      const rest = boxOf('rest', 'Everything else');
      shown.push(rest.node);
      for (const category of lists.categories) put(`rest:${category.name}`, category.name, category.rows, 'addon-category');
    }
    if (!shown.length) shown.push(el('p', { class: 'list-note', text: `No add-on matches “${text}”.` }));
    placeNodes(groups, shown);
  }
  draw();
  follow(draw, signal);
  const look = lookOf(context);
  // With a sign-in for some namespaces only, the answer is about the one the user was in.
  if (!look.reading && (!look.scan || (look.scan.scope && state.namespace !== '*' && look.scan.scope !== state.namespace))) readAddons(context);
  // Looked at: the badge counts what comes from now on. Refresh is no leaving.
  signal.addEventListener('abort', () => queueMicrotask(() => {
    const tab = state.tabs.find(item => item.id === state.active);
    if (tab?.section === 'addons' && tab.context === context) return;
    const now = choice(context); const unseen = listed.filter(id => ![...now.added, ...now.removed, ...now.seen].includes(id));
    if (unseen.length) markSeen(context, unseen).catch(() => { /* The badge stays, then. */ });
  }), { once: true });
  return root;
}

// ---- The line above a view whose add-on is not in the sidebar -------------------------------------------------
export function notAddedLine(tab) {
  const addon = state.context && core.addonOfTab(catalog(), tab);
  if (!addon) return null;
  const { context } = state;
  const slot = el('div', { class: 'addon-line' });
  const draw = () => {
    const now = choice(context); const { scan, error } = lookOf(context);
    // Without a choice the first look decides: it may be about to add this one.
    const missing = !now.added.includes(addon.id) && (now.known || Boolean(scan || error));
    if (missing === Boolean(slot.firstChild)) return;
    slot.replaceChildren(...(missing ? [el('div', { class: 'callout info' }, el('span', { text: `${addon.name} is not in this cluster’s sidebar.` }), button('Add to the sidebar', task(async () => { await addAddon(context, addon.id); $('#main').focus({ preventScroll: true }); }), 'compact'))] : []));
  };
  draw();
  follow(draw, state.pageAbort.signal);
  return slot;
}

// ---- The hint on the cluster overview -----------------------------------------------------------------------------
// Put into the page when the scan arrives.
export function withHint(root) {
  const { context } = state;
  const slot = el('div', { class: 'addon-line' });
  let shows = '';
  const done = act => task(async () => { await act(); if (document.activeElement === document.body) $('#main').focus({ preventScroll: true }); });
  const draw = () => {
    const news = core.news(catalog(), choice(context), lookOf(context).scan);
    const text = news.length ? core.hintText(news) : '';
    if (text === shows) return;
    shows = text;
    const ids = news.map(addon => addon.id);
    slot.replaceChildren(...(text ? [el('div', { class: 'callout info' }, el('span', { text }),
      button('Add to the sidebar', done(() => addAddons(context, ids)), 'compact'), button('Choose…', () => hooks.openView('addons'), 'compact'), button('Not now', done(() => markSeen(context, ids)), 'quiet compact'))] : []));
  };
  root.querySelector('.page-heading').after(slot);
  draw();
  follow(draw, state.pageAbort.signal);
  return root;
}

// ---- An add-on's Overview ---------------------------------------------------------------------------------------------
const labelled = (title, content, extra) => el('section', {}, el('div', { class: 'section-label' }, el('h2', { text: title }), extra), content);

// Its consoles and its kinds, each with Open; also on the page of SeaweedFS. Answers the sections that
// have something to show, and calls redraw when that may be other ones.
function consoleSection(addon, context) {
  if (!addon.consoles.length) return null;
  const { scan } = lookOf(context); const counts = scan?.found?.[addon.id]?.consoles || {};
  return labelled('Consoles', el('div', { class: 'addon-list' }, addon.consoles.map(item => {
    const count = counts[item.id] || 0; const view = core.consoleView(addon, item);
    const how = item.opens === 'inside' ? (item.signsIn ? 'Opens in Rubban, signed in' : 'Opens in Rubban') : 'Opens in your browser, through a port forward';
    const text = count ? `${how}${count > 1 ? ` · ${count} instances` : ''}` : scan ? 'No Service of this console was found' : how;
    const node = button('Open', task(() => openConsole(addon, item, context, count)), 'compact');
    node.setAttribute('aria-label', `Open ${view.tabTitle}`);
    return row(addon.icon, item.title, [text, count ? item.note : ''], count || !scan ? [node] : []);
  })));
}
function kindSection(addon, context) {
  const kinds = core.viewsOf(addon, served(context)).filter(view => view.section === 'resource');
  if (!kinds.length) return null;
  return labelled('Kinds', el('div', { class: 'addon-kinds' }, kinds.map(view => button([shell.icon('custom', 'ui-svg'), view.title], () => open(view), 'compact'))));
}

function notFound(addon, context, ...buttons) {
  const { scan } = lookOf(context);
  return el('div', { class: 'addon-missing' },
    empty(scan?.partial ? `${addon.name} was not found where Rubban could look.` : `${addon.name} was not found in this cluster.`, [...(scan?.notes || []), 'Rubban looks for any of these:'].join(' '), null, '◌'),
    el('ul', { class: 'addon-looks' }, addon.looksFor.map(text => el('li', { text }))),
    actions(buttons));
}

export function addonPage(tab) {
  const addon = addonOf(tab.resource); const { context } = state; const signal = state.pageAbort.signal;
  if (!addon) return empty('This add-on is not known', 'This version of Rubban has no add-on by that name.', button('All add-ons', () => hooks.openView('addons'), 'compact'));
  if (addon.page === 'seaweedfs') return seaweedPage({ addon, context, signal, namespace: () => lookOf(context).scan?.scope || '*', sections: () => [consoleSection(addon, context), kindSection(addon, context)], follow: draw => follow(draw, signal), notFound: () => notFound(addon, context, lookAgainButton(context)), documentation: documentation(addon), openWorkload });
  const root = page(addon.name, addon.summary, actions(documentation(addon), lookAgainButton(context)));
  const body = el('div');
  root.append(body);
  let shows = null; let ending = new AbortController();
  signal.addEventListener('abort', () => ending.abort(), { once: true });
  const draw = () => {
    const { scan, error, reading } = lookOf(context);
    const now = JSON.stringify([scan ? [scan.found[addon.id], scan.partial, scan.notes] : null, !scan && !reading && error?.message, served(context)]);
    if (now === shows) return;
    shows = now;
    ending.abort(); ending = new AbortController();
    if (!scan) { body.replaceChildren(error && !reading ? displayError(error, '', { retry: () => readAddons(context, { refresh: true }) }) : loading(`Looking for ${addon.name} in this cluster…`)); return; }
    const found = scan.found[addon.id];
    body.replaceChildren(...(found ? foundParts(addon, context, found, ending.signal) : [notFound(addon, context), kindSection(addon, context)]).filter(Boolean));
  };
  draw();
  follow(draw, signal);
  if (!lookOf(context).scan && !lookOf(context).reading) readAddons(context);
  return root;
}

const openWorkload = (kind, namespace, name) => hooks.showResource({ kind, metadata: { name, namespace } }, core.WORKLOAD_RESOURCE[kind]);

function foundParts(addon, context, found, signal) {
  const facts = el('dl', { class: 'addon-facts' }, [['Version', found.version], [found.namespaces.length === 1 ? 'Namespace' : 'Namespaces', found.namespaces.join(', ')], ['Found by', found.evidence.join(' · ')]]
    .filter(([, value]) => value).map(([name, value]) => [el('dt', { text: name }), el('dd', { text: value })]));
  const parts = [facts, consoleSection(addon, context), kindSection(addon, context)];
  if (found.namespaces.length) parts.splice(1, 0, ...workloadsAndServices(found, context, signal));
  return parts;
}

// The workloads the scan matched, live, and the Services in front of them.
function workloadsAndServices(found, context, signal) {
  const wanted = new Set(found.workloads.map(item => `${item.kind}/${item.namespace}/${item.name}`));
  const byKind = new Map(); const services = new Map(); const errors = new Map();
  const resourceOf = item => core.WORKLOAD_RESOURCE[item.kind];
  const workloads = table([], [
    { id: 'name', title: 'Name', class: 'name', locked: true, render: item => item.metadata.name, sort: item => item.metadata.name },
    { id: 'kind', title: 'Kind', render: item => item.kind, sort: item => item.kind },
    { id: 'namespace', title: 'Namespace', render: item => item.metadata.namespace, sort: item => item.metadata.namespace },
    { id: 'status', title: 'Status', render: item => { const now = workloadState(resourceOf(item), item); return badge(now.label, now.tone); }, sort: item => workloadState(resourceOf(item), item).label },
    { id: 'ready', title: 'Ready', render: item => workloadState(resourceOf(item), item).detail || '—' },
    { id: 'age', title: 'Age', render: item => age(item.metadata.creationTimestamp), sort: item => -(new Date(item.metadata.creationTimestamp).getTime() || 0) },
  ], item => hooks.showResource(item, resourceOf(item)), { id: 'addon:workloads', key: item => `${item.kind}/${item.metadata.namespace}/${item.metadata.name}`, stamp: liveStamp, pending: wanted.size > 0, menu: item => shell.rowMenu(resourceOf(item), item), rowTone: item => workloadState(resourceOf(item), item).tone, placeholder: 'Filter workloads…', empty: 'No workload of it was found.' });
  const list = el('div', { class: 'addon-list' }, loading('Loading its Services…'));
  let listed = '';
  const drawServices = () => {
    if (!services.size && !errors.has('services')) return;
    const own = core.servicesOf([...services.values()].flat(), [...byKind.values()].flat(), found.evidence);
    const shows = JSON.stringify([own.map(item => [item.metadata.namespace, item.metadata.name, item.spec.ports]), errors.get('services')]);
    if (shows === listed) return;
    listed = shows;
    list.replaceChildren(...(own.length ? own.map(service => el('div', { class: 'addon-service' },
      link(`${service.metadata.namespace} / ${service.metadata.name}`, () => hooks.showResource(service, 'services')),
      el('div', { class: 'addon-ports' }, (service.spec.ports || []).map(port => { const address = core.serviceAddress(service, port); const copy = copyButton(address, 'Copy address'); copy.setAttribute('aria-label', `Copy address ${address}`); return el('span', {}, el('span', { class: 'mono', text: `${port.port}${port.name ? ` ${port.name}` : ''}`, title: address }), copy); }))))
      : [el('p', { class: 'list-note', text: errors.get('services') || 'No Service of it was found.' })]));
  };
  // A product in many namespaces is one list of all of them.
  const spaces = found.namespaces.length > 4 ? ['*'] : found.namespaces;
  for (const namespace of spaces) {
    for (const [kind, resource] of Object.entries(core.WORKLOAD_RESOURCE)) {
      if (!found.workloads.some(item => item.kind === kind && (namespace === '*' || item.namespace === namespace))) continue;
      shell.liveList({ resource, context, namespace, signal, onData: items => {
        byKind.set(`${namespace}/${kind}`, items.filter(item => wanted.has(`${kind}/${item.metadata.namespace}/${item.metadata.name}`)).map(item => ({ ...item, kind })));
        workloads.update([...byKind.values()].flat()); drawServices();
      }, onError: error => toast(error.message, true) });
    }
    shell.liveList({ resource: 'services', context, namespace, signal, onData: items => { services.set(namespace, items); drawServices(); }, onError: error => { errors.set('services', `The Services could not be read: ${error.message}`); drawServices(); } });
  }
  return [labelled('Workloads', workloads), labelled('Services', list)];
}

// ---- Consoles ------------------------------------------------------------------------------------------------------------
const forwards = new Map(); // port forwards started for a console in the browser: id → { context, addon, console }
const consolesOf = (addon, item, context, namespace, signal) => get('/api/addons/consoles', { context, addon: addon.id, console: item.id, namespace }, { signal });

async function openConsole(addon, item, context, count) {
  if (item.opens !== 'inside' && count === 1) {
    const { items } = await consolesOf(addon, item, context, lookOf(context).scan?.scope || '*');
    if (items.length === 1) { await openInBrowser(addon, item, context, items[0]); return; }
  }
  open(core.consoleView(addon, item));
}

// Through the port forward that is there already, or a new one.
async function openInBrowser(addon, item, context, instance) {
  const target = { context, namespace: instance.namespace, service: instance.service, port: instance.port };
  const list = async () => (await get('/api/forwards', {}, { signal: AbortSignal.timeout(5000) })).items || [];
  let forward = core.forwardTo(await list(), target);
  if (!forward) {
    forward = await post('/api/forwards', { context, namespace: instance.namespace, resource: 'services', name: instance.service, localPort: 0, remotePort: instance.port });
    forwards.set(forward.id, { context, addon: addon.id, console: `${addon.id}/${item.id}` });
    hooks.forwardsChanged?.();
  }
  const { id } = forward;
  for (const end = Date.now() + 20000; ;) {
    if (forward?.status === 'ready' && forward.localPort) break;
    if (!forward || forward.status === 'error') throw new Error(forward?.error || 'The port forward stopped before it was ready.');
    if (Date.now() > end) throw new Error(`The port forward to ${instance.service} was not ready within 20 s. It is on Network › Port Forwarding.`);
    await new Promise(resolve => setTimeout(resolve, 300));
    forward = (await list()).find(other => other.id === id);
  }
  hooks.openExternal(core.consoleURL(instance, forward.localPort));
}

export function addonConsolePage(tab) {
  const [addonId, consoleId] = String(tab.resource || '').split('/');
  const addon = addonOf(addonId); const item = addon?.consoles.find(one => one.id === consoleId);
  if (!item) return empty('This console is not known', 'This version of Rubban has no console by that name.', button('All add-ons', () => hooks.openView('addons'), 'compact'));
  const { context, namespace } = state;
  const name = core.consoleName(addon, item);
  const target = instance => ({ context, addon: addon.id, console: item.id, namespace: instance.namespace, service: instance.service });
  const credentials = (instance, signal) => post('/api/addons/console/credentials', target(instance), { signal });
  const nothing = [`No ${name} found`, `No Service in ${namespace === '*' ? 'all namespaces' : `namespace ${namespace}`} serves this page. Pick another namespace or cluster.`];
  if (item.opens !== 'inside') return browserConsolePage({ addon, item, name, context, namespace, credentials, nothing });
  return consolePage({
    id: `${addon.id}/${item.id}`, title: name, description: item.signsIn ? `The page of ${addon.name} itself, signed in with the login its deployment has.` : `The page of ${addon.name} itself. It has no sign-in.`,
    emptyTitle: nothing[0], emptyText: nothing[1],
    list: signal => consolesOf(addon, item, context, namespace, signal),
    open: (instance, signal) => post('/api/addons/console/open', target(instance), { signal }),
    credentials: item.signsIn ? credentials : null,
    facts: instance => [instance.kind ? badge(instance.kind, 'info') : null, instance.image ? el('span', { class: 'mono', text: instance.image }) : null, podsText(instance), portText(instance)],
    note: item.note,
    away: () => open(core.mainView(addon)),
  });
}
const podsText = ({ pods }) => (pods.total ? `${pods.ready}/${pods.total} pods ready` : 'no pods behind the Service');
const portText = instance => `${instance.portName || 'port'} :${instance.port}${instance.scheme === 'https' ? ' (TLS)' : ''}`;

// A console that has to run in the browser: its instances, each with Open and the login Rubban knows.
function browserConsolePage({ addon, item, name, context, namespace, credentials, nothing }) {
  const signal = state.pageAbort.signal;
  const root = page(name, `Opens in your browser, through a port forward on 127.0.0.1. ${item.note || ''}`, actions(documentation(addon), button('↻ Refresh', () => read(), 'compact')));
  const list = el('div', { class: 'addon-list' }, loading(`Looking for ${name}…`));
  root.append(list);
  const line = instance => {
    const opening = button('↗ Open in browser', task(async () => { opening.disabled = true; try { await openInBrowser(addon, item, context, instance); } finally { opening.disabled = false; } }), 'primary compact');
    opening.setAttribute('aria-label', `Open ${instance.namespace}/${instance.service} in the browser`);
    const node = row(addon.icon, `${instance.namespace} / ${instance.service}`, [[podsText(instance), portText(instance), instance.version ? `version ${instance.version}` : ''].filter(Boolean).join(' · ')], [opening]);
    if (instance.login) node.querySelector('.addon-text').append(loginLine(instance, () => credentials(instance, signal)));
    return node;
  };
  async function read() {
    try {
      const { items } = await consolesOf(addon, item, context, namespace, signal);
      list.replaceChildren(...(items.length ? items.map(line) : [empty(...nothing)]));
    } catch (error) { if (!signal.aborted) list.replaceChildren(displayError(error, '', { retry: read })); }
  }
  read();
  return root;
}
// The login of a console that Rubban does not sign in to, read when it is asked for.
function loginLine(instance, read) {
  const values = el('span', { class: 'mono' }); let login = null; let shown = false;
  const known = async () => { login ||= await read(); return login; };
  const reveal = button('Reveal', task(async () => { await known(); shown = !shown; reveal.textContent = shown ? 'Hide' : 'Reveal'; values.textContent = shown ? `${login.username} / ${login.password}` : ''; }), 'quiet compact');
  const copy = (label, pick) => button(label, task(async () => { await navigator.clipboard.writeText(pick(await known())); toast('Copied to clipboard.'); }), 'quiet compact');
  return el('div', { class: 'addon-login' }, el('span', { text: `Login: ${sourceOf(instance.login)}` }), values, reveal, copy('Copy user name', value => value.username), copy('Copy password', value => value.password));
}

// ---- Row actions ------------------------------------------------------------------------------------------------------------
const ACTION_ICONS = { Suspend: '⏸', Pause: '⏸', Resume: '⏵' };
async function runAction(addon, action, resource, item, context) {
  const { name, namespace } = item.metadata;
  if (!await confirmAction(action.help || `${action.label}.`, name, { destructive: action.danger, context })) return;
  const answer = await post('/api/addons/action', { context, addon, action: action.id, name, ...(namespace ? { namespace } : {}) }, { signal: AbortSignal.timeout(60000) });
  toast(answer.done || action.done); hooks.afterMutation?.();
}
// The catalog's actions for a row menu (Renew now, Suspend …), whether or not the add-on is in the sidebar.
export const addonItems = (resource, item, context = state.context) => core.actionsFor(catalog(), resource, item)
  .map(({ addon, action }) => ({ icon: ACTION_ICONS[action.label] || '↻', label: action.label, title: action.help, danger: action.danger, addon, action: task(() => runAction(addon, action, resource, item, context)) }));
Object.assign(hooks, { addonItems, addAddon, removeAddon });
