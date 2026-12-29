import test from 'node:test';
import assert from 'node:assert/strict';
import * as addons from './addons-core.js';

// A small catalog in the shape of GET /api/addons/catalog.
const kinds = (group, ...pairs) => pairs.map(([name, title]) => ({ title, resource: `${name}.${group}`, name, group, allOfGroup: false }));
const product = (id, name, extra = {}) => ({ id, name, category: 'Storage', summary: `${name} does things.`, docs: 'https://example.com', page: '', icon: 'storage', looksFor: [], resources: [], consoles: [], actions: [], ...extra });
const CATALOG = [
  product('argocd', 'Argo CD', { category: 'GitOps and delivery', page: 'argocd', icon: 'argo', resources: kinds('argoproj.io', ['applications', 'Applications'], ['appprojects', 'AppProjects']) }),
  product('rabbitmq', 'RabbitMQ', { category: 'Messaging and streaming', page: 'rabbitmq', icon: 'queue', resources: kinds('rabbitmq.com', ['queues', 'Queues']) }),
  product('seaweedfs', 'SeaweedFS', { page: 'seaweedfs', consoles: [{ id: 'admin', title: 'Admin dashboard', opens: 'inside' }, { id: 'master', title: 'Master status', opens: 'inside' }], resources: kinds('seaweed.seaweedfs.com', ['buckets', 'Buckets']) }),
  product('grafana', 'Grafana', { consoles: [{ id: 'grafana', title: 'Grafana', opens: 'inside' }], resources: kinds('grafana.integreatly.org', ['grafanadashboards', 'Dashboards']) }),
  product('loki', 'Loki'),
  product('gatekeeper', 'OPA Gatekeeper', { category: 'Security and policy', resources: [...kinds('templates.gatekeeper.sh', ['constrainttemplates', 'Constraint Templates']), { title: 'Constraints', resource: '', name: '', group: 'constraints.gatekeeper.sh', allOfGroup: true }] }),
  product('external-secrets', 'External Secrets', { resources: kinds('external-secrets.io', ['externalsecrets', 'External Secrets']) }),
];
const byId = id => CATALOG.find(addon => addon.id === id);
const choice = (lists = {}) => ({ known: true, added: [], removed: [], seen: [], ...lists });
const found = (...ids) => ({ found: Object.fromEntries(ids.map(id => [id, { evidence: [`Deployment ${id} in ${id}`], namespaces: [id], version: '', workloads: [], consoles: {} }])), partial: false, notes: [] });
const DISCOVERY = [
  { name: 'pods', group: '', kind: 'Pod', verbs: ['list'] },
  { name: 'applications', group: 'argoproj.io', kind: 'Application', verbs: ['get', 'list'] },
  { name: 'queues', group: 'rabbitmq.com', kind: 'Queue', verbs: ['list'] },
  { name: 'k8srequiredlabels', group: 'constraints.gatekeeper.sh', kind: 'K8sRequiredLabels', verbs: ['list'] },
  { name: 'k8sallowedrepos', group: 'constraints.gatekeeper.sh', kind: 'K8sAllowedRepos', verbs: ['list'] },
  { name: 'k8sallowedrepos/status', group: 'constraints.gatekeeper.sh', kind: 'K8sAllowedRepos', verbs: ['get'] },
  { name: 'widgets', group: 'example.com', kind: 'Widget', verbs: ['list'] },
];
const SERVED = addons.servedKinds(CATALOG, DISCOVERY);

test('a cluster without an entry has no choice yet, and a damaged entry reads as an empty one', () => {
  assert.deepEqual(addons.choiceOf({}, 'prod'), { known: false, added: [], removed: [], seen: [] });
  assert.deepEqual(addons.choiceOf(undefined, 'prod'), { known: false, added: [], removed: [], seen: [] });
  assert.deepEqual(addons.choiceOf({ addonsByContext: { prod: { added: ['loki'], seen: 'x' }, staging: { added: ['argocd'] } } }, 'prod'), { known: true, added: ['loki'], removed: [], seen: [] });
});

test('Add, Remove and Not now each write their own lists of their own cluster', () => {
  assert.deepEqual(addons.addChanges(choice({ added: ['loki'] }), 'prod', ['argocd', 'loki']), [{ path: ['addonsByContext', 'prod', 'added'], value: ['loki', 'argocd'] }]);
  assert.deepEqual(addons.addChanges(choice({ removed: ['grafana', 'loki'] }), 'prod', ['grafana']), [
    { path: ['addonsByContext', 'prod', 'added'], value: ['grafana'] }, { path: ['addonsByContext', 'prod', 'removed'], value: ['loki'] }]);
  assert.deepEqual(addons.removeChanges(choice({ added: ['argocd', 'loki'] }), 'prod', 'loki'), [
    { path: ['addonsByContext', 'prod', 'added'], value: ['argocd'] }, { path: ['addonsByContext', 'prod', 'removed'], value: ['loki'] }]);
  assert.deepEqual(addons.seenChanges(choice({ seen: ['loki'] }), 'prod', ['grafana']), [{ path: ['addonsByContext', 'prod', 'seen'], value: ['loki', 'grafana'] }]);
});

test('Argo CD and RabbitMQ stay in the sidebar of a cluster that runs them and has no choice yet', () => {
  assert.deepEqual(addons.addedBefore(addons.choiceOf({}, 'prod'), found('argocd', 'rabbitmq', 'loki')), ['argocd', 'rabbitmq']);
  assert.deepEqual(addons.addedBefore(addons.choiceOf({}, 'prod'), found('loki')), []);
  assert.deepEqual(addons.addedBefore(choice({ removed: ['argocd'] }), found('argocd')), [], 'a choice is a choice');
  assert.deepEqual(addons.addedBefore(addons.choiceOf({}, 'prod'), null), []);
});

test('a first look that could not read everything leaves the question of the two open', () => {
  const partial = { ...found('argocd'), partial: true }; const nobody = addons.choiceOf({}, 'prod');
  assert.deepEqual(addons.openAfter(['dev'], 'prod', choice({ added: ['argocd'] }), partial), ['dev', 'prod']);
  assert.deepEqual(addons.openAfter([], 'prod', nobody, { ...found(), partial: true }), ['prod'], 'also when it found neither');
  assert.deepEqual(addons.addedBefore(choice({ added: ['argocd'] }), found('argocd', 'rabbitmq'), true), ['rabbitmq'], 'a later look adds what the first one missed');
  assert.deepEqual(addons.openAfter(['dev', 'prod'], 'prod', choice({ added: ['argocd', 'rabbitmq'] }), found('argocd', 'rabbitmq')), ['dev'], 'a complete look settles it');
  assert.deepEqual(addons.openAfter(['prod'], 'prod', choice({ added: ['argocd'] }), found('argocd', 'rabbitmq')), ['prod'], 'not when what it found could not be saved');
  for (const said of [{ removed: ['rabbitmq'] }, { seen: ['rabbitmq'] }]) assert.deepEqual(addons.addedBefore(choice(said), found('rabbitmq'), true), [], 'what the user said counts');
});

test('what is remembered of the discovery is only what the catalog is about', () => {
  assert.deepEqual(SERVED.map(kind => `${kind.name}.${kind.group}`), ['applications.argoproj.io', 'queues.rabbitmq.com', 'k8srequiredlabels.constraints.gatekeeper.sh', 'k8sallowedrepos.constraints.gatekeeper.sh']);
});

test('a kind is listed only when the cluster serves it, and a whole group is an entry per kind', () => {
  assert.deepEqual(addons.kindsOf(byId('argocd'), SERVED), [{ title: 'Applications', resource: 'applications.argoproj.io' }]);
  assert.deepEqual(addons.kindsOf(byId('gatekeeper'), SERVED).map(kind => kind.title), ['K8sAllowedRepos', 'K8sRequiredLabels']);
  assert.deepEqual(addons.kindsOf(byId('seaweedfs'), SERVED), []);
});

test('the sidebar: one entry for an add-on with one thing to show, a group for one with more, All add-ons last', () => {
  const nodes = addons.sidebarNodes(CATALOG, choice({ added: ['loki', 'seaweedfs', 'argocd', 'gone'] }), SERVED);
  assert.deepEqual(nodes.map(node => node.title), ['Argo CD', 'SeaweedFS', 'Loki', 'All add-ons'], 'in the order of the catalog, without one it does not have');
  assert.equal(nodes[0].id, 'addon:argocd');
  assert.deepEqual(nodes[0].children.map(node => node.title), ['Manage', 'Applications']);
  assert.deepEqual(nodes[1].children.map(node => node.title), ['Overview', 'Admin dashboard'], 'the master page is on the Overview only');
  assert.deepEqual([nodes[2].section, nodes[2].resource, nodes[2].children], ['addon', 'loki', undefined]);
  assert.equal(nodes[3].section, 'addons');
  // The kinds of RabbitMQ's operators are missing in most clusters: then it is one entry, its console.
  assert.equal(addons.sidebarNodes(CATALOG, choice({ added: ['rabbitmq'] }), [])[0].section, 'rabbitmq');
  assert.deepEqual(addons.sidebarNodes(CATALOG, choice({ added: ['rabbitmq'] }), SERVED)[0].children.map(node => node.title), ['Console', 'Queues']);
});

test('a tab carries the name of the add-on, never only Overview', () => {
  const titles = id => addons.viewsOf(byId(id), addons.servedKinds(CATALOG, byId(id).resources.filter(kind => kind.name).map(kind => ({ ...kind, kind: 'K' })))).map(view => view.tabTitle);
  assert.deepEqual(titles('argocd'), ['Argo CD · Manage', 'Argo CD Applications', 'Argo CD AppProjects']);
  assert.deepEqual(titles('rabbitmq'), ['RabbitMQ', 'RabbitMQ Queues']);
  assert.deepEqual(titles('seaweedfs'), ['SeaweedFS', 'SeaweedFS admin dashboard', 'SeaweedFS master status', 'SeaweedFS Buckets']);
  assert.deepEqual(titles('grafana'), ['Grafana', 'Grafana console', 'Grafana Dashboards']);
  assert.deepEqual(titles('external-secrets'), ['External Secrets · Overview', 'External Secrets']);
});

test('a console is called by its product', () => {
  const name = (id, title) => addons.consoleName(product(id, id), { id: 'x', title });
  assert.equal(name('SeaweedFS', 'Admin dashboard'), 'SeaweedFS admin dashboard');
  assert.equal(name('Prometheus Operator', 'Alertmanager'), 'Alertmanager');
  assert.equal(name('Longhorn', 'Longhorn UI'), 'Longhorn UI');
  assert.equal(name('Linkerd', 'Linkerd dashboard'), 'Linkerd dashboard');
});

test('the palette offers the views of an add-on that was found, and says that it is not in the sidebar', () => {
  const views = addons.viewsNotAdded(CATALOG, choice({ added: ['argocd'] }), SERVED, found('argocd', 'rabbitmq'));
  assert.deepEqual(views.map(view => view.tabTitle), ['RabbitMQ', 'RabbitMQ Queues']);
  assert.equal(views[0].trail[0].title, 'RabbitMQ · not in the sidebar');
  assert.deepEqual(addons.viewsNotAdded(CATALOG, choice(), SERVED, null), []);
});

test('which add-on a tab belongs to: a kind opened under Custom Resources belongs to none', () => {
  const of = tab => addons.addonOfTab(CATALOG, tab)?.id;
  assert.equal(of({ section: 'argocd' }), 'argocd');
  assert.equal(of({ section: 'console', resource: 'seaweedfs/admin' }), 'seaweedfs');
  assert.equal(of({ section: 'addon', resource: 'loki' }), 'loki');
  assert.equal(of({ section: 'addon', resource: 'gone' }), undefined);
  assert.equal(of({ section: 'resource', resource: 'applications.argoproj.io', trail: ['Add-ons'] }), 'argocd');
  assert.equal(of({ section: 'resource', resource: 'applications.argoproj.io', trail: ['Argo CD'] }), 'argocd', 'a tab saved by an older version');
  assert.equal(of({ section: 'resource', resource: 'applications.argoproj.io', trail: ['Custom Resources', 'argoproj.io'] }), undefined);
  assert.equal(of({ section: 'resource', resource: 'k8sallowedrepos.constraints.gatekeeper.sh', trail: ['Add-ons'] }), 'gatekeeper');
  assert.equal(of({ section: 'resource', resource: 'pods', trail: ['Workloads'] }), undefined);
  assert.equal(addons.viewOfTab(CATALOG, { section: 'console', resource: 'seaweedfs/master' }).tabTitle, 'SeaweedFS master status');
  assert.equal(addons.viewOfTab(CATALOG, { section: 'resource', resource: 'pods' }), null);
});

test('a title inside a sentence keeps the name of its product', () => {
  assert.equal(addons.inSentence('Argo CD Applications', CATALOG), 'Argo CD applications');
  assert.equal(addons.inSentence('Config Maps', CATALOG), 'config maps');
});

test('the badge counts what was found and never spoken about', () => {
  const ids = (lists, scan) => addons.news(CATALOG, choice(lists), scan).map(addon => addon.id);
  const scan = found('argocd', 'loki', 'grafana', 'seaweedfs', 'not-in-this-catalog');
  assert.deepEqual(ids({ added: ['argocd'], removed: ['grafana'], seen: ['loki'] }, scan), ['seaweedfs']);
  assert.deepEqual(ids({}, null), []);
});

test('the hint names three add-ons and counts the rest', () => {
  const text = (...names) => addons.hintText(names.map(name => ({ name })));
  assert.equal(text('Argo CD'), 'Rubban has a page for Argo CD, which runs in this cluster.');
  assert.equal(text('Argo CD', 'RabbitMQ'), 'Rubban has pages for Argo CD and RabbitMQ that run in this cluster.');
  assert.equal(text('A', 'B', 'C', 'D'), 'Rubban has pages for A, B, C and D that run in this cluster.', 'never "and 1 more"');
  assert.equal(text('Argo CD', 'RabbitMQ', 'SeaweedFS', 'D', 'E', 'F', 'G', 'H'), 'Rubban has pages for Argo CD, RabbitMQ, SeaweedFS and 5 more that run in this cluster.');
});

test('what an add-on adds: the kinds the cluster serves when it runs there, else the ones it can have', () => {
  assert.equal(addons.addsText(byId('seaweedfs'), SERVED, null), 'Overview, admin dashboard, 1 kind');
  assert.equal(addons.addsText(byId('seaweedfs'), SERVED, { evidence: [] }), 'Overview, admin dashboard');
  assert.equal(addons.addsText(byId('argocd'), SERVED, null), 'Manage, 2 kinds');
  assert.equal(addons.addsText(byId('grafana'), SERVED, null), 'Overview, console, 1 kind');
});

test('the page: found, added, everything else by category; Add all leaves out what the user removed', () => {
  const lists = addons.pageLists(CATALOG, choice({ added: ['argocd', 'external-secrets'], removed: ['grafana'] }), found('argocd', 'loki', 'grafana', 'rabbitmq'));
  assert.deepEqual(lists.found.map(row => [row.addon.id, row.removed]), [['rabbitmq', false], ['grafana', true], ['loki', false]]);
  assert.deepEqual(lists.added.map(row => [row.addon.id, Boolean(row.found)]), [['argocd', true], ['external-secrets', false]]);
  assert.deepEqual(lists.categories.map(category => [category.name, category.rows.map(row => row.addon.id)]), [['Storage', ['seaweedfs']], ['Security and policy', ['gatekeeper']]]);
  assert.deepEqual(lists.addAll, ['rabbitmq', 'loki']);
});

test('the filter finds an add-on by its name, its category, its consoles and its kinds, every word of it', () => {
  const ids = text => CATALOG.filter(addon => addons.matchesFilter(addon, text)).map(addon => addon.id);
  assert.deepEqual(ids('rabbit'), ['rabbitmq']);
  assert.deepEqual(ids('constraint'), ['gatekeeper']);
  assert.deepEqual(ids('dashboard'), ['seaweedfs', 'grafana']);
  assert.deepEqual(ids('storage dashboard seaweed'), ['seaweedfs']);
  assert.equal(ids('').length, CATALOG.length);
});

test('"not found" says no more than was looked at', () => {
  assert.equal(addons.notFoundText({ partial: false }), 'Not found in this cluster');
  assert.equal(addons.notFoundText({ partial: true }), 'Not found where Rubban could look');
});

test('when an action fits: a value, not a value, a name with dots in brackets', () => {
  const paused = { metadata: { annotations: { 'autoscaling.keda.sh/paused': 'true' } } };
  assert.equal(addons.whenHolds('', {}), true);
  assert.equal(addons.whenHolds('spec.suspend=true', { spec: { suspend: true } }), true);
  assert.equal(addons.whenHolds('spec.suspend=true', { spec: {} }), false);
  assert.equal(addons.whenHolds('spec.suspend=true', {}), false);
  assert.equal(addons.whenHolds('!spec.suspend=true', {}), true, 'a missing field is not equal');
  assert.equal(addons.whenHolds('!spec.suspend=true', { spec: { suspend: true } }), false);
  assert.equal(addons.whenHolds('metadata.annotations[autoscaling.keda.sh/paused]=true', paused), true);
  assert.equal(addons.whenHolds('!metadata.annotations[autoscaling.keda.sh/paused]=true', paused), false);
});

test('the actions of an object come from the add-on that has its kind, and fit its state', () => {
  const flux = product('flux', 'Flux', { actions: [
    { id: 'suspend-kustomizations', label: 'Suspend', resource: 'kustomizations.kustomize.toolkit.fluxcd.io', when: '!spec.suspend=true' },
    { id: 'resume-kustomizations', label: 'Resume', resource: 'kustomizations.kustomize.toolkit.fluxcd.io', when: 'spec.suspend=true' },
    { id: 'suspend-helmreleases', label: 'Suspend', resource: 'helmreleases.helm.toolkit.fluxcd.io', when: '!spec.suspend=true' }] });
  const ids = item => addons.actionsFor([...CATALOG, flux], 'kustomizations.kustomize.toolkit.fluxcd.io', item).map(({ addon, action }) => `${addon}/${action.id}`);
  assert.deepEqual(ids({ spec: { suspend: true } }), ['flux/resume-kustomizations']);
  assert.deepEqual(ids({ spec: {} }), ['flux/suspend-kustomizations']);
  assert.deepEqual(addons.actionsFor(CATALOG, 'pods', {}), []);
});

test('the Services of an add-on select the pods of its workloads, or are what it was found by', () => {
  const workload = { metadata: { namespace: 'loki' }, spec: { template: { metadata: { labels: { app: 'loki', part: 'read' } } } } };
  const service = (name, namespace, selector) => ({ metadata: { name, namespace }, spec: { selector } });
  const names = addons.servicesOf([service('loki', 'loki', { app: 'loki' }), service('other', 'loki', { app: 'x' }), service('none', 'loki', undefined), service('twin', 'shop', { app: 'loki' })], [workload]).map(item => item.metadata.name);
  assert.deepEqual(names, ['loki']);
  assert.equal(addons.servicesOf([service('prometheus-operated', 'loki', { app: 'x' })], [workload], ['Service prometheus-operated in loki']).length, 1, 'one the scan found it by');
  assert.equal(addons.serviceAddress(service('loki', 'logs'), { port: 3100 }), 'loki.logs:3100');
});

test('a console in the browser uses the port forward that is there, and no console tunnel or moved one', () => {
  const target = { context: 'prod', namespace: 'argo', service: 'argo-server', port: 2746 };
  const forward = { id: 'a', context: 'prod', namespace: 'argo', resource: 'services', name: 'argo-server', remotePort: 2746, status: 'ready', localPort: 5000 };
  assert.equal(addons.forwardTo([forward], target)?.id, 'a');
  for (const other of [{ context: 'staging' }, { remotePort: 80 }, { status: 'error' }, { serverChanged: true }, { embedPort: 4000 }, { resource: 'pods' }]) assert.equal(addons.forwardTo([{ ...forward, ...other }], target), null, JSON.stringify(other));
  assert.equal(addons.consoleURL({ scheme: 'https', path: '/ui/' }, 5000), 'https://localhost:5000/ui/');
  assert.equal(addons.consoleURL({ scheme: 'http' }, 5000), 'http://localhost:5000/');
});
