import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import * as core from './menus-core.js';
const { placeMenu, placeAt } = core;

const WINDOW = { width: 1000, height: 700 };
const SIZE = { width: 200, height: 300 };
const covers = (place, size, point) => point.x >= place.left && point.x <= place.left + size.width && point.y >= place.top && point.y <= place.top + (place.height ?? size.height);

test('a menu opens with its corner 2 px from the pointer', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 100 }, SIZE, WINDOW), { left: 302, top: 102 });
});

test('at the right edge it opens to the left of the pointer', () => {
  assert.deepEqual(placeMenu({ x: 990, y: 100 }, SIZE, WINDOW), { left: 788, top: 102 });
});

test('without room below it opens above the pointer, a row away from its last item', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 600 }, SIZE, WINDOW), { left: 302, top: 272 });
});

// A Pod's menu in the smallest usual window: too high for either side of a row in the middle.
const POD = { width: 240, height: 563, danger: [500, 556] };
const SMALL = { width: 1280, height: 752 };

test('a menu that fits the window but neither side of the pointer slides up beside it, whole', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 408 }, POD, SMALL), { left: 302, top: 181 });
  assert.deepEqual(placeMenu({ x: 1200, y: 408 }, POD, SMALL), { left: 958, top: 181 });
});

test('beside the pointer it slides on until what deletes is a row away', () => {
  const high = { width: 240, height: 650, danger: [400, 456] };
  assert.deepEqual(placeMenu({ x: 300, y: 500 }, high, SMALL), { left: 302, top: 16 });
  assert.deepEqual(placeMenu({ x: 300, y: 480 }, high, SMALL), { left: 302, top: 8, height: 444 }, 'it cannot: it scrolls above');
});

test('in a window too low for the menu, or too narrow to stand beside the pointer, it scrolls inside the larger side', () => {
  assert.deepEqual(placeMenu({ x: 150, y: 100 }, SIZE, { width: 320, height: 320 }), { left: 112, top: 102, height: 210 });
  assert.deepEqual(placeMenu({ x: 150, y: 250 }, SIZE, { width: 320, height: 320 }), { left: 112, top: 8, height: 214 });
});

test('a button\'s menu opens below it, else above it, their right edges in line', () => {
  const dots = y => ({ left: 1240, right: 1262, top: y - 10, bottom: y + 10 });
  assert.deepEqual(placeAt(dots(100), POD, SMALL), { left: 1022, top: 114 });
  assert.deepEqual(placeAt(dots(700), POD, SMALL), { left: 1022, top: 109 });
  assert.deepEqual(placeAt(dots(700), SIZE, SMALL), { left: 1062, top: 386 }, 'closer when nothing in it deletes');
  assert.deepEqual(placeAt(dots(408), POD, SMALL), { left: 996, top: 181 }, 'without room for either it stands beside the button');
  assert.deepEqual(placeAt({ left: 0, right: 1270, top: 390, bottom: 420 }, POD, SMALL, true), { left: 1030, top: 8 }, 'a row, opened with the keyboard');
});

const inside = (place, height, size, viewport, at) => assert.ok(place.left >= 0 && place.top >= 0 && place.left + size.width <= viewport.width && place.top + height <= viewport.height, `${at} in ${viewport.width}x${viewport.height}: ${JSON.stringify(place)}`);
const clear = (place, height, size, y, at) => {
  if (!size.danger || size.danger[0] >= height) return;
  const [from, to] = [place.top + size.danger[0], Math.min(place.top + size.danger[1], place.top + height)];
  assert.ok(y <= from - 20 || y >= to + 20, `what deletes is level with ${at}: ${JSON.stringify(place)}`);
};
test('wherever a menu is opened, it is inside the window, never under the pointer, and what deletes is not beside it', () => {
  for (const viewport of [WINDOW, SMALL, { width: 640, height: 480 }, { width: 320, height: 240 }]) for (const whole of [SIZE, POD, { width: 240, height: 700, danger: [300, 356] }]) for (let x = 0; x <= viewport.width; x += 20) for (let y = 0; y <= viewport.height; y += 20) {
    const size = { ...whole, height: Math.min(whole.height, viewport.height - 16) }; // as the style sheet limits it
    const place = placeMenu({ x, y }, size, viewport); const height = place.height ?? size.height;
    inside(place, height, size, viewport, `${x},${y}`); clear(place, height, size, y, `${x},${y}`);
    assert.ok(!covers(place, size, { x, y }), `under the pointer at ${x},${y} in ${viewport.width}x${viewport.height}`);
    const rect = { left: x - 11, right: x + 11, top: y - 10, bottom: y + 10 };
    if (rect.left < 0 || rect.top < 0 || rect.right > viewport.width || rect.bottom > viewport.height) continue;
    const beside = placeAt(rect, size, viewport); const high = beside.height ?? size.height;
    inside(beside, high, size, viewport, `a button at ${x},${y}`); clear(beside, high, size, y, `a button at ${x},${y}`);
    assert.ok(!covers(beside, size, { x, y }), `over its button at ${x},${y} in ${viewport.width}x${viewport.height}`);
  }
});

const items = list => list.filter(item => item && item !== '-' && !item.heading);
const labels = list => items(list).map(item => item.label);
const run = (list, label) => items(list).find(item => item.label === label).action();
// Actions that only note what they were asked for.
const recorder = (...names) => { const calls = []; return [calls, Object.fromEntries(names.map(name => [name, (...args) => { calls.push([name, ...args]); }]))]; };

test('an object\'s menu: heading, Open details, its kind\'s actions, the common items, Edit, then what deletes', () => {
  const own = [{ label: 'Logs' }, { label: 'Evict', danger: true }, '-', { label: 'Edit', edit: true }, { label: 'Delete', danger: true }, { label: 'Renew now' }, false];
  const list = core.arrange({ heading: core.headingOf({ kind: 'Pod', name: 'web-1' }), first: [{ label: 'Open details' }], own, common: [{ label: 'Copy name' }] });
  assert.deepEqual(list[0], { heading: 'Pod', name: 'web-1', cluster: '' });
  assert.deepEqual(labels(list), ['Open details', 'Logs', 'Renew now', 'Copy name', 'Edit', 'Evict', 'Delete']);
});

test('an object that a cell links to comes last, under its own heading, with nothing that changes it', () => {
  const list = core.arrange({ heading: { heading: 'Pod', name: 'web-1' }, own: [{ label: 'Delete', danger: true }], linked: core.linkedItems({ kind: 'Namespace', name: 'shop' }, 'prod', {}) });
  assert.deepEqual(labels(list), ['Delete', 'Open', 'Copy name', 'Show only this namespace']);
  assert.equal(list.filter(item => item.heading).at(-1).name, 'shop');
  assert.deepEqual(labels(core.linkedItems({ kind: 'Node', name: 'node-1' }, 'prod', {})), ['Open', 'Copy name']);
});

test('a Secret offers neither Copy YAML nor Compare', () => {
  const object = { resource: 'secrets', name: 'login', namespace: 'shop', context: 'prod' };
  assert.deepEqual(labels(core.commonItems(object, { secret: true, map: true }, {})), ['Copy name', 'Copy namespace/name', 'Copy as kubectl', 'Show only this namespace', 'Map']);
});

test('an object known to be in a cluster behind an address only can be copied, and nothing else', () => {
  const [calls, act] = recorder('copy');
  const list = core.remoteItems({ kind: 'Deployment', name: 'web', namespace: 'shop' }, 'prod.example.com:6443', act);
  assert.equal(list[0].cluster, 'prod.example.com:6443');
  assert.deepEqual(labels(list), ['Copy name', 'Copy namespace/name']);
  run(list, 'Copy namespace/name'); assert.deepEqual(calls, [['copy', 'shop/web']]);
});

test('a cluster-scoped object offers nothing about a namespace', () => {
  assert.deepEqual(labels(core.commonItems({ resource: 'nodes', name: 'node-1', namespace: '', context: 'prod' }, { timeline: true }, {})), ['Copy name', 'Copy as kubectl', 'Copy YAML', 'Compare…', 'Timeline of this object']);
});

test('Copy as kubectl names the kind, the object, its namespace and its own cluster, quoted where a shell needs it', () => {
  assert.equal(core.kubectlGet({ resource: 'certificates.cert-manager.io', name: 'web', namespace: 'shop', context: 'prod' }), 'kubectl get certificates.cert-manager.io web -n shop --context=prod -o yaml');
  assert.equal(core.kubectlGet({ resource: 'nodes', name: 'node-1', namespace: '', context: 'my prod' }), "kubectl get nodes node-1 '--context=my prod' -o yaml");
  assert.throws(() => core.kubectlGet({ resource: 'nodes', name: 'node-1', context: 'a"; rm' }), /Not copied/);
});

test('every item acts on the cluster its menu was built for', () => {
  const object = { resource: 'pods', name: 'web-1', namespace: 'shop', context: 'prod' };
  const [calls, act] = recorder('copy', 'copyYAML', 'onlyNamespace', 'compare', 'snapshot', 'map', 'timeline', 'open', 'only', 'whatChanged', 'onlyCluster', 'target');
  for (const item of items(core.commonItems(object, { snapshot: true, map: true, timeline: true }, act))) item.action();
  assert.ok(calls.filter(([name]) => name !== 'copy').every(call => call.flat().some(value => value === 'prod' || value?.context === 'prod')), JSON.stringify(calls));
  calls.length = 0;
  run(core.linkedItems({ kind: 'Namespace', name: 'shop' }, 'prod', act), 'Show only this namespace'); run(core.linkedItems({ kind: 'Node', name: 'n' }, 'prod', act), 'Open');
  run(core.eventItems({ reason: 'Failed', target: { kind: 'Pod', name: 'web-1' } }, 'prod', act), 'Open the involved object');
  run(core.forwardItems({ resource: 'services', name: 'web', namespace: 'shop' }, 'prod', act), 'Open the Service');
  run(core.problemItems({ kind: 'Pod', name: 'web-1', namespace: 'shop' }, 'prod', { ...act, own: [] }), 'Show only this cluster');
  run(core.applicationItems({ name: 'web', namespace: 'shop' }, 'prod', act), 'Show only this namespace');
  assert.equal(calls.length, 6); assert.ok(calls.every(call => call.includes('prod')), JSON.stringify(calls));
});

test('an object outside the cluster in front says which cluster it is in', () => {
  assert.equal(core.problemItems({ kind: 'Pod', name: 'web-1', elsewhere: 'Production' }, 'prod', { own: [] })[0].cluster, 'Production');
  assert.equal(core.fleetCellItems({ kind: 'Deployment', name: 'web', label: 'Production' }, 'prod', {})[0].cluster, 'Production');
});

test('an event without an object, and one in a list that cannot be filtered, leave those items out', () => {
  assert.deepEqual(labels(core.eventItems({ reason: 'Started', message: 'ok', target: {} }, 'prod', {})), ['Open details', 'Copy message']);
  assert.deepEqual(labels(core.eventItems({ reason: 'Started', target: { kind: 'Pod', name: 'a' } }, 'prod', {})), ['Open details', 'Open the involved object']);
});

test('a label chip copies and filters; a finalizer has only its name', () => {
  const [calls, act] = recorder('copy', 'filter');
  for (const item of items(core.labelItems('app', 'web', act))) item.action();
  assert.deepEqual(calls, [['copy', 'app=web'], ['copy', 'web'], ['filter', 'app=web']]);
  assert.deepEqual(labels(core.labelItems('kubernetes.io/pvc-protection', '', { copy: act.copy })), ['Copy key']);
});

test('a container that does not run offers its logs and no shell, and an earlier run its previous logs', () => {
  const container = { name: 'web', image: 'web:1', running: false, previous: true, ports: [8080] };
  const list = core.containerItems(container, {});
  assert.deepEqual(items(list).filter(item => item.disabled).map(item => item.label), ['Shell', 'Attach', 'Forward port 8080…']);
  assert.ok(labels(list).includes('Previous logs'));
  assert.ok(!labels(core.containerItems({ ...container, init: true, ports: [] }, {})).includes('Shell'));
});

test('a tab closes what it says, and items with nothing to close are off', () => {
  const tab = { id: 't', context: 'prod' };
  const off = others => items(core.tabItems(tab, others, {})).filter(item => item.disabled).map(item => item.label);
  assert.deepEqual(off({ all: 1, right: 0, cluster: 1 }), ['Close others', 'Close tabs to the right', "Close this cluster's tabs"]);
  assert.deepEqual(off({ all: 3, right: 1, cluster: 2 }), []);
  assert.ok(!labels(core.tabItems(tab, { all: 1 }, {})).includes('Sign in again'));
  assert.ok(labels(core.tabItems({ ...tab, expired: true }, { all: 1 }, {})).includes('Sign in again'));
});

test('a pinned cluster is unpinned, and the one in front is not opened again', () => {
  const list = core.clusterItems({ context: 'prod', label: 'Production', front: true, pinned: true }, {});
  assert.ok(labels(list).includes('Unpin') && !labels(list).includes('Pin'));
  assert.equal(items(list).find(item => item.label === 'Open in this tab').disabled, true);
});

test('no menu starts with something destructive', () => {
  const danger = { label: 'Delete', danger: true };
  for (const list of [core.arrange({ heading: {}, own: [danger], common: [{ label: 'Copy name' }] }), core.releaseItems({ name: 'web', namespace: 'shop' }, 'prod', { own: [danger] }), core.problemItems({ name: 'a' }, 'prod', { own: [danger] }), core.forwardItems({ resource: 'pods', name: 'a', localPort: 1 }, 'prod', {})]) {
    assert.ok(!items(list)[0].danger); assert.ok(items(list).at(-1).danger);
  }
});

test('the lists are built from the cluster they are given, never from the one in front', () => {
  assert.doesNotMatch(readFileSync(new URL('./menus-core.js', import.meta.url), 'utf8'), /\bstate\b/);
  // menus.js compares with the cluster in front (is the object elsewhere?) and passes it on for the parts
  // of the window that show it: the sidebar, the page's links, the details, which hold their own.
  const lines = readFileSync(new URL('./menus.js', import.meta.url), 'utf8').split('\n').filter(line => line.includes('state.context') && !/===? state\.context|state\.contexts/.test(line));
  assert.deepEqual(lines.map(line => line.trim().slice(0, 60)).filter(line => !/^contextMenu\(\$\('(#navigation|\.context-control|\.status-conn)'\)|^const (main|remove) = /.test(line)), []);
});
