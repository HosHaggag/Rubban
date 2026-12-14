// The scheduler's "0/5 nodes are available: …" message, one plain line per reason with its node
// count, and which single change would help most. Pure. Texts follow kube-scheduler's own wording.

const RULES = [
  [/^Insufficient (cpu|memory|ephemeral-storage|pods|[\w./-]+)$/, m => ({ kind: `insufficient-${m[1]}`, text: m[1] === 'cpu' ? 'not enough free CPU for its requests' : m[1] === 'memory' ? 'not enough free memory for its requests' : m[1] === 'ephemeral-storage' ? 'not enough free local disk (ephemeral-storage) for its requests' : `not enough ${m[1]} available` })],
  [/^node\(s\) had untolerated taint \{(.*)\}$|^node\(s\) had taints? \{(.*)\},? that the pod didn't tolerate$/, m => ({ kind: 'taint', text: `a taint it does not tolerate (${(m[1] ?? m[2]).replace(/: ?$/, '')})` })],
  [/^node\(s\) didn't match Pod's node affinity\/selector$|^node\(s\) didn't match node selector$/, () => ({ kind: 'affinity', text: 'its nodeSelector or node affinity does not match them' })],
  [/^node\(s\) didn't match pod anti-affinity rules$|^node\(s\) didn't satisfy existing pods anti-affinity rules$/, () => ({ kind: 'anti-affinity', text: 'pod anti-affinity: a pod it must not share a node with is already there' })],
  [/^node\(s\) didn't match pod affinity rules$/, () => ({ kind: 'pod-affinity', text: 'pod affinity: none of the pods it must run next to are there' })],
  [/^node\(s\) had volume node affinity conflict$/, () => ({ kind: 'volume-zone', text: 'its volume is bound to another zone or node' })],
  [/^Too many pods$/, () => ({ kind: 'max-pods', text: 'they already run as many pods as they allow' })],
  [/^node\(s\) didn't match pod topology spread constraints.*$/, () => ({ kind: 'spread', text: 'placing it there would break its topology spread constraints' })],
  [/^node\(s\) didn't have free ports for the requested pod ports$/, () => ({ kind: 'ports', text: 'the host port it asks for is already taken' })],
  [/^node\(s\) were unschedulable$/, () => ({ kind: 'cordoned', text: 'they are cordoned' })],
  [/^node\(s\) had unbound immediate PersistentVolumeClaims$|^pod has unbound immediate PersistentVolumeClaims$/, () => ({ kind: 'unbound-claim', text: 'its PersistentVolumeClaim is not bound yet' })],
  [/^node\(s\) exceed max volume count$/, () => ({ kind: 'volume-count', text: 'they already have as many volumes attached as they allow' })],
];

const ADVICE = {
  'insufficient-cpu': 'Lower its CPU request, free CPU (scale something down) or add nodes.',
  'insufficient-memory': 'Lower its memory request, free memory or add nodes.',
  taint: 'Add a matching toleration, or run it on nodes without that taint.',
  affinity: 'Fix the labels its nodeSelector or node affinity asks for, or label a node to match.',
  'anti-affinity': 'Relax the anti-affinity (preferred instead of required), or add nodes.',
  'volume-zone': 'Run it in the zone where its volume is, or move the volume.',
  'max-pods': 'Add nodes, or raise the nodes\' maxPods.',
  spread: 'Relax the spread constraint (whenUnsatisfiable: ScheduleAnyway), or add nodes in the short zone.',
  ports: 'Drop the hostPort, or add nodes.',
  cordoned: 'Uncordon a node when it is safe.',
  'unbound-claim': 'Look at the PersistentVolumeClaim: it must be bound before the pod can be placed.',
};

// { total, reasons: [{ count, kind, text, raw }], advice } or null when the message is not the
// scheduler's. count is null for reasons stated without one (an unbound claim).
export function schedulingReasons(message = '') {
  const m = /(\d+)\/(\d+) nodes are available:\s*(.*)$/s.exec(message);
  if (!m) return null;
  const total = Number(m[2]);
  const body = m[3].split(/\.\s*preemption:/)[0].replace(/\.\s*$/, '');
  // Split on ", " outside braces: a taint is written {key: value}.
  const parts = []; let depth = 0; let start = 0;
  for (let i = 0; i < body.length; i++) {
    if (body[i] === '{') depth++;
    else if (body[i] === '}') depth--;
    else if (depth === 0 && body[i] === ',' && body[i + 1] === ' ') { parts.push(body.slice(start, i)); start = i + 2; }
  }
  parts.push(body.slice(start));
  const reasons = [];
  for (const part of parts.map(p => p.trim()).filter(Boolean)) {
    const counted = /^(\d+) (.*)$/.exec(part);
    const count = counted ? Number(counted[1]) : null; const rest = counted ? counted[2] : part;
    const rule = RULES.find(([re]) => re.test(rest));
    const parsed = rule ? rule[1](rule[0].exec(rest)) : { kind: 'other', text: rest };
    reasons.push({ count, raw: part, ...parsed });
  }
  reasons.sort((a, b) => (b.count ?? Infinity) - (a.count ?? Infinity));
  const top = reasons[0];
  let advice = '';
  if (top && ADVICE[top.kind]) {
    if (top.count === null || top.count >= total) advice = `Every node is ruled out by this: ${ADVICE[top.kind]}`;
    else if (reasons.length > 1) advice = `The biggest group (${top.count} of ${total} nodes): ${ADVICE[top.kind]} The other nodes have other reasons, listed above.`;
    else advice = ADVICE[top.kind];
  }
  return { total, reasons, advice };
}

// "2 of 5 nodes: not enough free CPU for its requests"
export const reasonLine = (reason, total) => `${reason.count === null ? 'All nodes' : `${reason.count} of ${total} node${total === 1 ? '' : 's'}`}: ${reason.text}`;
