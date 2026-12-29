import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { jsonPath } from './format.js';
import { podQueries, nodeQueries, clusterQueries, namespaceQueries, pvcQueries, podPattern, stepFor } from './promql.js';
import { TEMPLATES, templateFor } from './templates.js';

const require = createRequire(import.meta.url);
const YAML = require('yaml');

test('printer-column JSONPath handles fields, indexes, wildcards and filters', () => {
  const object = { spec: { replicas: 3, hosts: ['a', 'b'] }, status: { conditions: [{ type: 'Ready', status: 'True', reason: 'Ok' }, { type: 'Synced', status: 'False' }] }, metadata: { labels: { 'app.kubernetes.io/name': 'web' } } };
  assert.deepEqual(jsonPath(object, '.spec.replicas'), [3]);
  assert.deepEqual(jsonPath(object, '.spec.hosts[0]'), ['a']);
  assert.deepEqual(jsonPath(object, '.spec.hosts[-1]'), ['b']);
  assert.deepEqual(jsonPath(object, '.spec.hosts[*]'), ['a', 'b']);
  assert.deepEqual(jsonPath(object, '.status.conditions[?(@.type=="Ready")].status'), ['True']);
  assert.deepEqual(jsonPath(object, ".status.conditions[?(@.type!='Ready')].type"), ['Synced']);
  assert.deepEqual(jsonPath(object, '{.spec.replicas}'), [3]);
  assert.deepEqual(jsonPath(object, '.missing.field'), []);
});

test('PromQL builders quote label values and scope workload pods', () => {
  const pod = podQueries('team-a', 'web-1');
  assert.match(pod.cpu, /^sum\(rate\(container_cpu_usage_seconds_total\{namespace="team-a",pod=~"web-1",container!="",container!="POD"\}\[5m\]\)\)$/);
  assert.match(podQueries('team-a', 'web-1', 'nginx').memory, /container="nginx"/);
  assert.match(podQueries('ns', ['a.b', 'c']).cpu, /pod=~"a\\\\.b\|c"/);
  assert.ok(new RegExp(`^${podPattern('StatefulSet', 'db').regex}$`).test('db-0'));
  assert.ok(!new RegExp(`^${podPattern('StatefulSet', 'db').regex}$`).test('db-x'));
  assert.match(nodeQueries('node-a', '10.0.0.1').cpu, /node="node-a"/);
  assert.match(nodeQueries('node-a', '10.0.0.1').cpu, /instance=~"\(node-a\|10\\\\\.0\\\\\.0\\\\\.1\)\(:\[0-9\]\+\)\?"/);
  assert.match(clusterQueries(['n1']).cpu, /node=~"n1"/);
  assert.doesNotMatch(clusterQueries(null).cpu, /node=~/);
  assert.match(namespaceQueries('a"b').cpu, /namespace="a\\"b"/);
  assert.match(pvcQueries('ns', 'data').used, /persistentvolumeclaim="data"/);
  assert.equal(stepFor(3600), 15);
  assert.equal(stepFor(7 * 86400), 2520);
});

test('the cluster charts of many workers name the few nodes that are not', () => {
  const workers = Array.from({ length: 300 }, (_, i) => `ip-10-0-${i >> 8}-${i & 255}.eu-west-1.compute.internal`);
  const control = ['cp-1', 'cp-2', 'cp-3'];
  // The server refuses a query longer than 4,000 characters.
  for (const [key, query] of Object.entries(clusterQueries(workers, control))) assert.ok(query.length < 1000, `${key}: ${query.length} characters`);
  assert.equal(clusterQueries(workers, control).memory, 'sum(container_memory_working_set_bytes{id="/",node!="",node!~"cp-1|cp-2|cp-3"})');
  assert.equal(clusterQueries(workers, control).pods, 'count(kube_pod_info{node!="",node!~"cp-1|cp-2|cp-3"})');
  assert.equal(clusterQueries(control, workers).memory, 'sum(container_memory_working_set_bytes{id="/",node=~"cp-1|cp-2|cp-3"})');
  // A managed cluster shows no control-plane nodes: its workers are every node.
  assert.equal(clusterQueries(workers, []).memory, 'sum(container_memory_working_set_bytes{id="/",node!=""})');
  assert.equal(clusterQueries([], workers).pods, 'count(kube_pod_info{node=~"^$"})');
});

test('the Metrics of a Deployment count its own pods, not those of workloads named after it', () => {
  const own = new RegExp(`^${podPattern('Deployment', 'shop').regex}$`);
  for (const pod of ['shop-7c66c444db-x2k9p', 'shop-5d9f8b7c6-zz4wq', 'shop-b59c8-4x7wq']) assert.match(pod, own);
  // A StatefulSet, a Job or DaemonSet, a CronJob of the same name, another Deployment.
  for (const pod of ['shop-postgresql-0', 'shop-db-0', 'shop-migrate-x7k2p', 'shop-db-x7k2p', 'shop-agent-9xk2p', 'shop-29768399-abcde', 'shop-api-7c66c444db-x2k9p', 'shopper-7c66c444db-x2k9p']) assert.doesNotMatch(pod, own);
  assert.match('my.shop-7c66c444db-x2k9p', new RegExp(`^${podPattern('Deployment', 'my.shop').regex}$`));
});

test('every create template is valid YAML for its kind and maps to its resource view', () => {
  for (const template of TEMPLATES) {
    const docs = YAML.parseAllDocuments(template.build('team-a')).map(doc => doc.toJS());
    assert.equal(docs[0].kind, template.kind, template.kind);
    assert.ok(docs[0].apiVersion, `${template.kind} has apiVersion`);
    assert.ok(docs[0].metadata?.name, `${template.kind} has a name`);
  }
  assert.equal(templateFor('deployments').kind, 'Deployment');
  assert.equal(templateFor('ingresses').kind, 'Ingress');
  assert.equal(templateFor('networkpolicies').kind, 'NetworkPolicy');
  assert.equal(templateFor('priorityclasses').kind, 'PriorityClass');
  assert.equal(templateFor('endpoints').kind, 'Endpoints');
  assert.equal(templateFor('verticalpodautoscalers.autoscaling.k8s.io').kind, 'VerticalPodAutoscaler');
  assert.equal(templateFor('nodes'), null);
});

test('windowed tables render the visible rows plus overscan, and nothing extra while scrolling inside it', async () => {
  const { windowRange, covers } = await import('./virtual.js');
  // 2000 rows of 33px; the viewport shows rows 100–121.
  assert.deepEqual(windowRange({ count: 2000, rowHeight: 33, offset: 3300, height: 700, overscan: 10 }), [90, 132]);
  // List starts below the visible area (page heading above it): first rows only.
  assert.deepEqual(windowRange({ count: 2000, rowHeight: 33, offset: -200, height: 700, overscan: 10 }), [0, 26]);
  // Hidden or scrolled past: the nearest edge, never an empty window.
  assert.deepEqual(windowRange({ count: 2000, rowHeight: 33, offset: -5000, height: 700, overscan: 10 }), [0, 20]);
  assert.deepEqual(windowRange({ count: 50, rowHeight: 33, offset: 5000, height: 700, overscan: 10 }), [30, 50]);
  assert.deepEqual(windowRange({ count: 0, rowHeight: 33, offset: 0, height: 700 }), [0, 0]);
  // Scrolling within the rendered overscan needs no re-render; past it does.
  const rendered = windowRange({ count: 2000, rowHeight: 33, offset: 3300, height: 700, overscan: 10 });
  assert.ok(covers(rendered, windowRange({ count: 2000, rowHeight: 33, offset: 3500, height: 700, overscan: 0 })));
  assert.ok(!covers(rendered, windowRange({ count: 2000, rowHeight: 33, offset: 4000, height: 700, overscan: 0 })));
});

test('niceMax rounds byte axes in powers of two and other axes in 1-2-5 steps', async () => {
  const { niceMax } = await import('./charts.js');
  const GiB = 1024 ** 3;
  assert.equal(niceMax(931 * GiB, { binary: true }), 1024 * GiB);
  assert.equal(niceMax(186 * GiB, { binary: true }), 256 * GiB);
  assert.equal(niceMax(3 * GiB, { binary: true }), 4 * GiB);
  assert.equal(niceMax(GiB, { binary: true }), GiB);
  assert.equal(niceMax(0.4, { binary: true }), 0.5);
  assert.equal(niceMax(73.9), 100);
  assert.equal(niceMax(15.9), 20);
  assert.equal(niceMax(0), 1);
});

test('planColumns keeps name and status whole and hides the least important columns first', async () => {
  const { planColumns } = await import('./virtual.js');
  const total = list => Math.round(list.reduce((a, b) => a + b, 0));
  const pods = [
    { id: '', width: 28, fixed: true }, { id: 'name', width: 185, label: 70, protect: true }, { id: 'namespace', width: 92, label: 98 },
    { id: 'containers', width: 86, label: 105, give: 5 }, { id: 'cpu', width: 104, label: 55, min: 76 }, { id: 'memory', width: 104, label: 82, min: 76 },
    { id: 'ready', width: 60, label: 72, give: 6 }, { id: 'restarts', width: 71, label: 90 }, { id: 'node', width: 70, label: 63, give: 2 },
    { id: 'qos', width: 74, label: 57, give: 1 }, { id: 'age', width: 47, label: 57, give: 4 }, { id: 'status', width: 135, label: 72, protect: true },
    { id: '', width: 42, fixed: true }];
  // 1280 wide window: only QoS gives way, and the usage bars narrow a little.
  const wide = planColumns(pods, 1000);
  assert.deepEqual(wide.hide, ['qos']);
  assert.equal(total(wide.widths), 1000);
  const kept = pods.filter(cell => !wide.hide.includes(cell.id));
  assert.ok(wide.widths[kept.findIndex(c => c.id === 'name')] >= 185);
  assert.equal(wide.widths[kept.findIndex(c => c.id === 'status')], 135);
  // 1000 wide window: QoS, Node, Age, Containers and Ready give way, in that order; name and status whole.
  const narrow = planColumns(pods, 720);
  assert.deepEqual(narrow.hide, ['qos', 'node', 'age', 'containers', 'ready']);
  const rest = pods.filter(cell => !narrow.hide.includes(cell.id));
  assert.ok(total(narrow.widths) <= 720);
  assert.ok(narrow.widths[rest.findIndex(c => c.id === 'name')] >= 185);
  assert.equal(narrow.widths[rest.findIndex(c => c.id === 'status')], 135);
  // It fits: nothing hidden, the spare room goes to the name.
  const roomy = planColumns(pods, 1300);
  assert.deepEqual(roomy.hide, []); assert.equal(roomy.widths[1], 185 + 1300 - 1098);
  // Nothing may give way: protected columns narrow last, never below their floor.
  const stuck = planColumns([{ id: 'name', width: 400, label: 60, protect: true }, { id: 'message', width: 600, label: 80 }, { id: 'status', width: 120, label: 60, protect: true }], 500);
  assert.deepEqual(stuck.hide, []);
  assert.ok(stuck.widths[0] >= 140 && stuck.widths[1] >= 80 && stuck.widths[2] >= 64);
});

test('rowTarget moves between rows and stops at the ends', async () => {
  const { rowTarget } = await import('./virtual.js');
  assert.equal(rowTarget('ArrowDown', 0, 2000), 1);
  assert.equal(rowTarget('ArrowUp', 0, 2000), 0);
  assert.equal(rowTarget('ArrowDown', 1999, 2000), 1999);
  assert.equal(rowTarget('PageDown', 10, 2000, 18), 28);
  assert.equal(rowTarget('PageUp', 5, 2000, 18), 0);
  assert.equal(rowTarget('Home', 700, 2000), 0);
  assert.equal(rowTarget('End', 3, 2000), 1999);
  assert.equal(rowTarget('Enter', 3, 2000), null);
  assert.equal(rowTarget('ArrowDown', 0, 0), null);
});

test('planColumns never takes less than a pixel from a column (that only adds an ellipsis)', async () => {
  const { planColumns } = await import('./virtual.js');
  const cells = [{ id: '', width: 28, fixed: true }, { id: 'name', width: 120, protect: true }, { id: 'labels', width: 220 }, { id: 'keys', width: 220 }, { id: 'expires', width: 127 }, { id: 'age', width: 50 }];
  const { widths } = planColumns(cells, 762);
  assert.equal(widths.reduce((a, b) => a + b, 0), 762);
  assert.equal(widths[4], 127); assert.equal(widths[5], 50);
  assert.ok(widths.every(Number.isInteger));
});
