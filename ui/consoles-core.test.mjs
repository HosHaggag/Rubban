import test from 'node:test';
import assert from 'node:assert/strict';
import { consoleKey, inNamespace, chooseInstance, sameInstances, toClose, secretPlace, rememberPlace, originFor, frameAddress, tunnelOf, sourceOf, statusLine, PHASES, OPEN_LIMIT } from './consoles-core.js';

const orders = { id: 'mq/orders-mq', namespace: 'mq', port: 15672 };
const billing = { id: 'billing/billing-mq', namespace: 'billing', port: 15672 };

test('a console is one instance of one product in one cluster', () => {
  const keys = [consoleKey('a', 'rabbitmq', orders), consoleKey('b', 'rabbitmq', orders), consoleKey('a', 'grafana', orders), consoleKey('a', 'rabbitmq', billing), consoleKey('a', 'rabbitmq', { ...orders, port: 1 })];
  assert.equal(new Set(keys).size, keys.length);
  assert.equal(consoleKey('a', 'rabbitmq', { ...orders, image: 'new' }), keys[0]);
});

test('a namespace choice filters the instances, and the console on screen stays while it is among them', () => {
  const items = [billing, orders];
  assert.deepEqual(inNamespace(items, '*'), items);
  assert.deepEqual(inNamespace(items, 'mq'), [orders]);
  assert.equal(chooseInstance(items, orders.id, billing.id), orders);
  assert.equal(chooseInstance([billing], orders.id, billing.id), billing);
  assert.equal(chooseInstance(items, undefined, orders.id), orders);
  assert.equal(chooseInstance(items, undefined, 'gone/x'), billing);
  assert.equal(chooseInstance([], orders.id, orders.id), null);
  assert.ok(sameInstances([orders], [{ ...orders }]));
  assert.ok(!sameInstances([orders], [{ ...orders, image: 'new' }]));
});

test('a fifth console closes the one not looked at for the longest, never the one in front', () => {
  const entry = (name, shownAt, front = false) => ({ name, shownAt, front });
  const four = [entry('a', 1, true), entry('b', 5), entry('c', 3), entry('d', 4)];
  assert.equal(OPEN_LIMIT, 4);
  assert.deepEqual(toClose(four.slice(0, 3)), []);
  assert.deepEqual(toClose(four).map(e => e.name), ['c']);
  assert.deepEqual(toClose(four, 2).map(e => e.name), ['c', 'd', 'b']);
});

test('an address with something like a credential in it is not written down', () => {
  for (const place of ['/?token=x', '/cb?a=1&code=x', '/x?state=y#/z', '/?access_token=x', '/#/login?password=x', '/#access_token=x&expires=1', '/?client_secret=x', '/?api_key=x', '/?apiKey=x', '/?username=a&password=b#/login', '/?X-Amz-Security-Token=x']) assert.ok(secretPlace(place), place);
  for (const place of ['/', '/#/queues/%2F/orders', '/#/queues?page=1&name=token', '/files?path=/secret/key', '/graph?g0.expr=up&g0.tab=0', '/?keyword=x&statement=y&encode=1', '/#!/alerts']) assert.ok(!secretPlace(place), place);
});

test('the newest fifty places are kept, one per console', () => {
  let places = {};
  for (let i = 0; i < 55; i++) places = rememberPlace(places, `k${i}`, `/p${i}`);
  assert.equal(Object.keys(places).length, 50);
  assert.equal(places.k4, undefined);
  const moved = rememberPlace(places, 'k5', '/new');
  assert.equal(moved.k5, '/new');
  assert.equal(Object.keys(moved).at(-1), 'k5');
  assert.equal(rememberPlace(moved, 'k5', '/new'), moved, 'the same place writes nothing');
  assert.equal(rememberPlace(moved, 'k5', '/x?code=1'), moved);
  assert.equal(rememberPlace(moved, 'k5', 'https://elsewhere/'), moved);
  assert.equal(rememberPlace(moved, 'k5', `/${'x'.repeat(2000)}`), moved);
});

test('a frame starts at its place, under the host name of the page, and nowhere else', () => {
  const opened = { origin: 'http://127.0.0.1:5000' };
  assert.equal(originFor(opened, '127.0.0.1'), 'http://127.0.0.1:5000');
  assert.equal(originFor(opened, 'localhost'), 'http://localhost:5000');
  assert.equal(frameAddress('http://localhost:5000', '/#/queues/%2F/orders'), 'http://localhost:5000/#/queues/%2F/orders');
  for (const place of [undefined, '', 'x', '//evil.example/', 'javascript:alert(1)', '/\\evil.example']) assert.equal(frameAddress('http://127.0.0.1:5000', place), 'http://127.0.0.1:5000/', String(place));
});

test('the tunnel is found by the port of the console, whatever its forward is called now', () => {
  const list = [{ id: 'x', status: 'error', embedPort: 5000 }, { id: 'y', status: 'ready', embedPort: 5001, localPort: 41000 }, { id: 'z', status: 'ready' }];
  assert.equal(tunnelOf(list, 5000).state, 'lost');
  assert.deepEqual(tunnelOf(list, 5001), { state: 'up', localPort: 41000 });
  assert.equal(tunnelOf(list, 5002).state, 'stopped');
  assert.deepEqual(tunnelOf([{ status: 'ready', embedPort: 1, serverChanged: true }], 1), { state: 'moved', connected: true, why: '' });
});

test('where a login comes from is said once when both halves come from one Secret', () => {
  assert.equal(sourceOf({ username: 'Secret mq-default-user › username', password: 'Secret mq-default-user › password' }), 'Secret mq-default-user (username, password)');
  assert.equal(sourceOf({ username: 'RabbitMQ default (guest)', password: 'RabbitMQ default (guest)' }), 'RabbitMQ default (guest)');
  assert.equal(sourceOf({ username: 'chart default (user)', password: 'Secret mq › rabbitmq-password' }), 'chart default (user) and Secret mq › rabbitmq-password');
  assert.equal(sourceOf(null), '');
});

test('the status line says what happens, in words', () => {
  const at = { product: 'RabbitMQ', service: 'orders-mq', context: 'dev', login: { username: 'Secret mq-default-user › username', password: 'Secret mq-default-user › password' } };
  const say = extra => statusLine({ ...at, ...extra }).text;
  assert.equal(say({ phase: 'opening', tunnel: { state: 'stopped' } }), 'Connecting…');
  assert.equal(say({ phase: '' }), 'Connecting…');
  assert.equal(say({ phase: 'signing-in', user: 'ann' }), 'Signing in as ann…');
  assert.deepEqual(statusLine({ ...at, phase: 'signed-in', user: 'ann' }), { text: 'Signed in as ann', level: 'good' });
  assert.equal(say({ phase: 'signed-in' }), 'Signed in');
  assert.equal(say({ phase: 'open' }), 'Open');
  assert.equal(say({ phase: 'signed-in', user: 'ann', tunnel: { state: 'lost' } }), 'Reconnecting: the tunnel to orders-mq was lost');
  assert.equal(say({ phase: 'waiting' }), 'Reconnecting: the tunnel to orders-mq was lost');
  assert.equal(say({ phase: 'refused' }), 'RabbitMQ refused the login from Secret mq-default-user. Sign in by hand.');
  assert.equal(say({ phase: 'refused', login: { username: 'RabbitMQ default (guest)', password: 'RabbitMQ default (guest)' } }), 'RabbitMQ refused the login from RabbitMQ default (guest). Sign in by hand.');
  assert.equal(say({ phase: 'unreadable', reason: 'Secret mq-default-user is forbidden.' }), 'The login could not be read: Secret mq-default-user is forbidden. Sign in by hand.');
  assert.equal(say({ phase: 'signed-in', tunnel: { state: 'stopped' } }), 'The port forward was stopped.');
  assert.equal(say({ phase: 'signed-in', tunnel: { state: 'moved', connected: true } }), '“dev” now points at another cluster in your kubeconfig. This is still connected to the cluster it pointed at before. Reload the console to open it on the new one.');
  assert.equal(say({ phase: 'waiting', tunnel: { state: 'moved', connected: false, why: '“dev” is no longer in the kubeconfig, so this console has no cluster to connect to.' } }), '“dev” is no longer in the kubeconfig, so this console has no cluster to connect to.');
});

test('every message of the bridge about the sign-in has a status', () => {
  for (const [message, phase] of Object.entries(PHASES)) assert.notEqual(statusLine({ phase, product: 'P', service: 's', context: 'c' }).text, 'Connecting…', message);
});
