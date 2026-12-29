// The columns of the lists (kinds.js) as far as they need no browser: what a row's stamp is made of.
import test from 'node:test';
import assert from 'node:assert/strict';
import { installFakeBrowser } from './fake-dom.mjs';

installFakeBrowser();
const { pageContext } = await import('./kinds.js');
const { createUsage } = await import('./usage.js');

const pod = (name, version, { app = name.split('-')[0], node = 'n1', cpu = '100m', phase = 'Running', claim } = {}) => ({ kind: 'Pod', metadata: { uid: name, name, namespace: 'shop', resourceVersion: version, labels: { app } }, spec: { nodeName: node, containers: [{ name: 'c', resources: { requests: { cpu } } }], volumes: claim ? [{ persistentVolumeClaim: { claimName: claim } }] : [] }, status: { phase } });
const row = (kind, name, spec = {}) => ({ kind, metadata: { uid: name, name, namespace: 'shop', resourceVersion: '1' }, spec });
const web = row('Deployment', 'web', { selector: { matchLabels: { app: 'web' } } });

test('a row is made anew for a change it shows, not for one of any pod in the cluster', () => {
  const ctx = pageContext(createUsage({ api: async () => ({}) }));
  const rows = { web, node: row('Node', 'n1'), namespace: row('Namespace', 'shop'), service: row('Service', 'web', { selector: { app: 'web' } }), budget: row('PodDisruptionBudget', 'web', { selector: { matchLabels: { app: 'web' } } }), claim: row('PersistentVolumeClaim', 'data') };
  const shown = pods => { ctx.setPods(pods); return Object.fromEntries(Object.entries(rows).map(([id, item]) => [id, ctx.shows(item)])); };
  const changed = (from, to) => Object.keys(rows).filter(id => from[id] !== to[id]);
  const start = shown([pod('web-1', '1', { claim: 'data' }), pod('api-1', '1')]);
  assert.deepEqual(changed(start, shown([pod('web-1', '2', { claim: 'data' }), pod('api-1', '7')])), [], 'pods that changed in nothing a row shows');
  assert.deepEqual(changed(start, shown([pod('web-1', '1', { claim: 'data' }), pod('api-1', '2', { cpu: '1' })])), ['node', 'namespace'], 'the requests of a pod of another workload');
  assert.deepEqual(changed(start, shown([pod('web-1', '2', { claim: 'data', phase: 'Failed' }), pod('api-1', '1')])), ['web', 'node', 'namespace'], 'its own pod ended');
  assert.deepEqual(changed(start, shown([pod('web-2', '1', { claim: 'data' }), pod('api-1', '1')])), ['claim'], 'the pod named in the row');
  assert.deepEqual(changed(start, shown(null)), ['web', 'node', 'namespace', 'claim'], 'the pods can no longer be read');
});
