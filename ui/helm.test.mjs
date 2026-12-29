// The Helm pages: how a release's time reads, and what the Values box of an Upgrade means when it is sent.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

const browser = installFakeBrowser();
const { state } = await import('./kit.js');
const helm = await import('./helm.js');

const tick = () => new Promise(resolve => setTimeout(resolve, 0));
const release = { name: 'payments', namespace: 'platform', chart: 'payments-api-2.4.0', context: 'staging' };
const field = name => document.querySelector(`#action-dialog [name="${name}"]`);

test('a release’s time is an age, whatever zone it was deployed from', () => {
  const updated = Date.now() - 150_000; // two minutes and a half, so a slow run is not three
  assert.equal(helm.ago(new Date(updated).toISOString()), '2m ago');
  // What the server makes of "2026-12-28 17:59:51 +0300 +03", and what `helm history` prints.
  const riyadh = new Date(updated + 3 * 3600_000).toISOString();
  assert.equal(helm.ago(riyadh.replace('Z', '+03:00')), '2m ago');
  assert.equal(helm.ago(riyadh.replace(/\.\d+Z/, '.075374633+03:00')), '2m ago');
  assert.deepEqual([helm.ago('-'), helm.ago(''), helm.ago(undefined)], ['-', '—', '—']);
});

// Opens the dialog; answer(values) lets the request for the release's values answer, fail() lets it fail.
function open(t) {
  state.context = 'staging'; browser.requests.length = 0;
  t.after(() => browser.respondWith(() => ({})));
  let settle;
  browser.respondWith(request => (request.path === '/api/helm/release' ? new Promise((resolve, reject) => { settle = { answer: values => resolve({ values }), fail: reject }; }) : {}));
  helm.upgradeDialog(release);
  field('chart').value = 'fake/payments-api';
  return new Promise(resolve => setTimeout(() => resolve(settle), 0));
}
async function submit() {
  document.querySelector('#action-dialog form').dispatch('submit');
  await tick();
  return browser.writes().at(-1).body;
}

test('an emptied Values box is sent, and means none of the release’s own values', { timeout: 2000 }, async t => {
  const { answer } = await open(t);
  answer('replicaCount: 0\n');
  await tick();
  assert.equal(field('values').value, 'replicaCount: 0\n');
  field('values').value = '';
  assert.equal((await submit()).values, '');
});

test('an Upgrade sent before the release’s values were read keeps them', { timeout: 2000 }, async t => {
  const { answer } = await open(t);
  assert.match(field('values').placeholder, /^Reading the release’s values/);
  assert.equal('values' in await submit(), false, 'an empty box that was never filled is not sent');
  field('values').value = 'replicaCount: 3\n';
  assert.equal((await submit()).values, 'replicaCount: 3\n', 'what was typed meanwhile is');
  answer('replicaCount: 0\n');
  await tick();
  assert.equal(field('values').value, 'replicaCount: 3\n');
});

test('when the release’s values cannot be read the box says so, and left empty it keeps them', { timeout: 2000 }, async t => {
  for (const settle of [({ fail }) => fail(new Error('Command timed out after 60000 ms')), ({ answer }) => answer('')]) {
    const request = await open(t);
    settle(request);
    await tick();
    assert.match(field('values').placeholder, /^The release’s values could not be read/);
    assert.equal('values' in await submit(), false);
  }
});
