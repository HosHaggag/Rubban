import test from 'node:test';
import assert from 'node:assert/strict';
import { statusOf } from './status.js';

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
