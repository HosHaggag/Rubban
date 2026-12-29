import test from 'node:test';
import assert from 'node:assert/strict';
import { statusOf, statusTone, printedTone } from './status.js';

test('a node reads like the Nodes list: Ready, NotReady, or NotReady · no heartbeat', () => {
  const node = status => ({ status: { nodeInfo: { kubeletVersion: 'v1.33.5' }, conditions: [{ type: 'Ready', status, reason: status === 'Unknown' ? 'NodeStatusUnknown' : 'KubeletReady' }] } });
  assert.deepEqual(statusOf(node('True')), ['Ready', 'good']);
  assert.deepEqual(statusOf(node('Unknown')), ['NotReady · no heartbeat', 'bad']);
  assert.deepEqual(statusOf(node('False')), ['NotReady', 'bad']);
  // Anything else with a Ready condition keeps its reason, as before.
  assert.deepEqual(statusOf({ status: { conditions: [{ type: 'Ready', status: 'False', reason: 'Progressing' }] } }), ['Progressing', 'warn']);
  assert.deepEqual(statusOf({ status: { conditions: [{ type: 'Ready', status: 'True' }] } }), ['Ready', 'good']);
});

test('pods: a waiting reason wins, then not-ready containers, then the phase', () => {
  const pod = (phase, statuses) => ({ status: { phase, containerStatuses: statuses } });
  assert.deepEqual(statusOf(pod('Running', [{ ready: false, state: { waiting: { reason: 'CrashLoopBackOff' } } }])), ['CrashLoopBackOff', 'bad']);
  assert.deepEqual(statusOf(pod('Running', [{ ready: false, state: { running: {} } }])), ['Running · not ready', 'warn']);
  assert.deepEqual(statusOf(pod('Running', [{ ready: true, state: { running: {} } }])), ['Running', 'good']);
  assert.deepEqual(statusOf({ metadata: { deletionTimestamp: '2026-12-15T00:00:00Z' }, status: { phase: 'Running' } }), ['Terminating', 'warn']);
});

test('an Argo CD application: Degraded and Missing in red, Progressing in amber', () => {
  assert.deepEqual(statusOf({ status: { health: { status: 'Degraded' } } }), ['Degraded', 'bad']);
  assert.deepEqual(statusOf({ status: { health: { status: 'Missing' } } }), ['Missing', 'bad']);
  assert.deepEqual(statusOf({ status: { health: { status: 'Progressing' } } }), ['Progressing', 'warn']);
  assert.deepEqual(statusOf({ status: { health: { status: 'Healthy' } } }), ['Healthy', 'good']);
});

const conditions = (...list) => ({ status: { conditions: list.map(([type, status, reason]) => ({ type, status, reason })) } });

test('the words of custom kinds, whatever their case: green, red, amber, and amber for one nobody knows', () => {
  assert.deepEqual(statusOf({ status: { phase: 'Healthy' } }), ['Healthy', 'good']);
  assert.deepEqual(statusOf({ status: { phase: 'PartiallyFailed' } }), ['PartiallyFailed', 'bad']);
  assert.deepEqual(statusOf({ status: { phase: 'yellow' } }), ['yellow', 'warn']);
  assert.deepEqual(statusOf({ status: { state: 'ready' } }), ['ready', 'good']);
  assert.deepEqual(statusOf({ status: { state: 'ERROR' } }), ['ERROR', 'bad']);
  assert.deepEqual(statusOf({ status: { phase: 'Released' } }), ['Released', 'warn']);
  assert.equal(statusTone({ status: { phase: 'Released' } }), '', 'an unknown word says nothing about the row');
  assert.equal(statusTone({ status: { phase: 'green' } }), 'good');
  assert.deepEqual(statusOf({ status: { state: { running: {} } } }), ['—', ''], 'a state that is no word');
});

test('conditions of a kind without Ready: trouble first, then what is missing, then what is good', () => {
  assert.deepEqual(statusOf(conditions(['Reconciled', 'True'], ['Degraded', 'True', 'ScalingFailed'])), ['ScalingFailed', 'bad']);
  assert.deepEqual(statusOf(conditions(['Synced', 'False', 'ReconcileError'])), ['ReconcileError', 'warn']);
  assert.deepEqual(statusOf(conditions(['Synced', 'False'])), ['Not synced', 'warn']);
  assert.deepEqual(statusOf(conditions(['Degraded', 'False'], ['Established', 'True'])), ['Established', 'good']);
  // The RabbitMQ cluster operator.
  assert.deepEqual(statusOf(conditions(['AllReplicasReady', 'True'], ['ClusterAvailable', 'True'], ['ReconcileSuccess', 'True'])), ['Ready', 'good']);
  assert.deepEqual(statusOf(conditions(['AllReplicasReady', 'False', 'NotAllPodsReady'], ['ReconcileSuccess', 'True'])), ['NotAllPodsReady', 'warn']);
  assert.deepEqual(statusOf(conditions(['Progressing', 'True'], ['Paused', 'True'])), ['—', ''], 'conditions that are neither');
  assert.deepEqual(statusOf(conditions(['NotReady', 'True'], ['Unavailable', 'True'])), ['—', '']);
});

test('what was an answer before the conditions stays one', () => {
  assert.deepEqual(statusOf({ spec: { suspend: true }, ...conditions(['Failed', 'True', 'X']) }), ['Suspended', 'warn']);
  assert.deepEqual(statusOf({ status: { phase: 'Running', conditions: [{ type: 'Failed', status: 'True' }] } }), ['Running', 'good']);
});

test('a printed status: True and False, ready of all, or a word', () => {
  assert.deepEqual(['True', 'false', '3/3', '1/3', 'Degraded', 'Unknown', 'Whatever'].map(printedTone), ['good', 'warn', 'good', 'warn', 'bad', 'warn', '']);
});
