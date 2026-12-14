import test from 'node:test';
import assert from 'node:assert/strict';
import { schedulingReasons, reasonLine } from './scheduling.js';

test('the scheduler message becomes one line per reason, biggest group first', () => {
  const r = schedulingReasons('0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 2 Insufficient cpu, 2 node(s) didn\'t match Pod\'s node affinity/selector. preemption: 0/5 nodes are available: 2 No preemption victims found for incoming pod, 3 Preemption is not helpful for scheduling.');
  assert.equal(r.total, 5);
  assert.deepEqual(r.reasons.map(x => reasonLine(x, r.total)), [
    '2 of 5 nodes: not enough free CPU for its requests',
    '2 of 5 nodes: its nodeSelector or node affinity does not match them',
    '1 of 5 nodes: a taint it does not tolerate (node-role.kubernetes.io/control-plane)',
  ]);
  assert.match(r.advice, /^The biggest group \(2 of 5 nodes\): Lower its CPU request/);
});

test('one reason for every node, claims, zones, spread, anti-affinity and unknown text', () => {
  const all = schedulingReasons('0/3 nodes are available: 3 Insufficient memory.');
  assert.match(all.advice, /^Every node is ruled out by this: Lower its memory request/);
  const claim = schedulingReasons('0/3 nodes are available: pod has unbound immediate PersistentVolumeClaims. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.');
  assert.equal(reasonLine(claim.reasons[0], 3), 'All nodes: its PersistentVolumeClaim is not bound yet');
  const mixed = schedulingReasons('0/6 nodes are available: 2 node(s) had volume node affinity conflict, 3 node(s) didn\'t match pod anti-affinity rules, 1 node(s) didn\'t match pod topology spread constraints.');
  assert.deepEqual(mixed.reasons.map(x => x.kind), ['anti-affinity', 'volume-zone', 'spread']);
  const odd = schedulingReasons('0/2 nodes are available: 2 node(s) had something new.');
  assert.equal(odd.reasons[0].kind, 'other'); assert.equal(odd.advice, '');
  assert.equal(schedulingReasons('Back-off restarting failed container'), null);
});
