import test from 'node:test';
import assert from 'node:assert/strict';
import { syncDefaults, syncOptionsSent, autoSync, runsHere, destinationCluster } from './argocd-core.js';

const app = syncPolicy => ({ metadata: { name: 'storefront' }, spec: { syncPolicy } });
// What a form answers for its boxes and fields: a ticked box is 'on', an unticked one is not there.
const form = values => ({ get: name => (name in values ? values[name] : null) });

test('the Sync dialog opens with the sync options and the retry the application declares', () => {
  const declared = syncDefaults(app({ syncOptions: ['ServerSideApply=true', 'RespectIgnoreDifferences=true', 'CreateNamespace=false', 'Validate=false', 'PrunePropagationPolicy=background', 'SkipDryRunOnMissingResource=true'], retry: { limit: 3 } }));
  assert.deepEqual(Object.entries(declared.ticked).filter(([, on]) => on).map(([name]) => name), ['skipSchemaValidation', 'respectIgnoreDifferences', 'serverSideApply']);
  assert.equal(declared.prunePropagationPolicy, 'background');
  assert.deepEqual([declared.retry, declared.retryLimit], [true, 3]);
  assert.deepEqual(declared.others, ['SkipDryRunOnMissingResource=true'], 'an option without a box is named');
  for (const none of [undefined, null, {}, { syncOptions: null, retry: null }]) {
    const plain = syncDefaults(app(none));
    assert.ok(Object.values(plain.ticked).every(on => on === false));
    assert.deepEqual([plain.prunePropagationPolicy, plain.retry, plain.retryLimit, plain.others], ['', false, 5, []]);
  }
});

test('a retry without a limit the dialog can show keeps its own', () => {
  const shown = limit => { const { retry, retryLimit, retryHint } = syncDefaults(app({ retry: { limit } })); return [retry, retryLimit, retryHint]; };
  assert.deepEqual(shown(-1), [true, '', '∞']);
  assert.deepEqual(shown(500), [true, '', '500']);
  assert.equal(syncDefaults(app({ retry: { limit: 0 } })).retry, false, 'a limit of 0 is no retry');
  assert.equal(syncOptionsSent(form({ retry: 'on', retryLimit: '' }), true).retryLimit, undefined);
});

test('for one application every box counts, so an option turned off is turned off', () => {
  const sent = syncOptionsSent(form({ prune: 'on', serverSideApply: 'on', prunePropagationPolicy: '', retryLimit: '5' }), true);
  assert.deepEqual([sent.prune, sent.dryRun, sent.serverSideApply, sent.respectIgnoreDifferences, sent.prunePropagationPolicy, sent.retry], [true, false, true, false, '', false]);
});

test('for several applications only a ticked box is sent, and each keeps its own options', () => {
  const sent = JSON.parse(JSON.stringify(syncOptionsSent(form({ prune: 'on', createNamespace: 'on', prunePropagationPolicy: '', retryLimit: '5' }), false)));
  assert.deepEqual(sent, { prune: true, dryRun: false, applyOnly: false, force: false, createNamespace: true });
  const more = JSON.parse(JSON.stringify(syncOptionsSent(form({ prunePropagationPolicy: 'orphan', retry: 'on', retryLimit: '7' }), false)));
  assert.deepEqual([more.prunePropagationPolicy, more.retry, more.retryLimit], ['orphan', true, 7]);
});

test('auto-sync is on when it is declared and not switched off with enabled: false', () => {
  assert.equal(autoSync(app({ automated: {} })).on, true);
  assert.equal(autoSync(app({ automated: { enabled: true } })).on, true);
  assert.equal(autoSync(app({ automated: { enabled: false, prune: true } })).on, false);
  for (const none of [undefined, null, {}, { automated: null }]) assert.equal(autoSync(app(none)).on, false);
  assert.equal(autoSync(app({ automated: { prune: true, selfHeal: true } })).text, 'On · prune · self-heal');
  assert.equal(autoSync(app({ automated: { enabled: false, prune: true } })).text, 'Off');
});

test('the resources of an application are here only when its destination is the cluster Argo CD runs in', () => {
  const to = destination => ({ spec: { destination } });
  for (const [destination, here, cluster] of [
    [{ server: 'https://kubernetes.default.svc', namespace: 'shop' }, true, 'in-cluster'],
    [{ name: 'in-cluster', namespace: 'shop' }, true, 'in-cluster'],
    [{ server: 'https://prod.example.com:6443', namespace: 'shop' }, false, 'prod.example.com:6443'],
    [{ name: 'prod', namespace: 'shop' }, false, 'prod'],
    [{ server: 'https://kubernetes.default.svc.example.com', namespace: 'shop' }, false, 'kubernetes.default.svc.example.com'],
    [undefined, false, 'no cluster'],
  ]) {
    assert.equal(runsHere(to(destination)), here, JSON.stringify(destination));
    assert.equal(destinationCluster(to(destination)), cluster);
  }
});
