// The status word and tone of a list row ("Running" · good, "CrashLoopBackOff" · bad). Pure: no
// DOM, so it is unit tested and benchmarked in Node (scripts/bench-ui.mjs). It is cheap enough
// not to cache: computing it for 2,000 pods takes about half a millisecond, less than a per-object
// cache would cost to fill.

// The words kinds of all sorts use for status.phase and status.state, compared without case.
const WORDS = {
  good: ['running', 'active', 'bound', 'succeeded', 'available', 'ready', 'healthy', 'completed', 'complete', 'synced', 'deployed', 'enabled', 'established', 'valid', 'initialized', 'green'],
  bad: ['failed', 'lost', 'error', 'errored', 'degraded', 'invalid', 'failedvalidation', 'partiallyfailed', 'red'],
  warn: ['pending', 'progressing', 'paused', 'suspended', 'terminating', 'unknown', 'yellow'],
};
const TONE_OF = new Map(Object.entries(WORDS).flatMap(([tone, words]) => words.map(word => [word, tone])));
// 'good', 'warn' or 'bad' for a word that is known, '' for any other.
export const wordTone = word => TONE_OF.get(String(word).toLowerCase()) || '';
// A kind's own word: amber when nobody knows what it means, and then it says nothing about the row.
const inWords = word => [String(word), wordTone(word) || 'warn', Boolean(wordTone(word))];

// The tone of what a kind prints in a column such as Ready or Status: "True", "2/3" or one of its words.
export function printedTone(text) {
  const [, some, all] = /^(\d+)\/(\d+)$/.exec(text) || [];
  if (all) return some === all ? 'good' : 'warn';
  if (/^(true|false)$/i.test(text)) return /^true$/i.test(text) ? 'good' : 'warn';
  return wordTone(text);
}

// The conditions of a kind that has none called Ready: the RabbitMQ operator's ReconcileSuccess and
// AllReplicasReady, OpenTelemetry's or KEDA's own. One that says trouble when it is True comes first,
// then a good one that is False, then a good one that is True.
const TROUBLE = /(Degraded|Failed|Failure|Stalled|Error|ErrorOccurred)$/;
const GOOD = /^(?!Not|Un)\w*?(Ready|Available|Synced|Reconciled|ReconcileSuccess|Healthy|Established|Initialized|Valid)$/;
function fromConditions(conditions) {
  const trouble = conditions.find(c => c.status === 'True' && TROUBLE.test(c.type));
  if (trouble) return [trouble.reason || trouble.type, 'bad', true];
  const missing = conditions.find(c => c.status === 'False' && GOOD.test(c.type));
  if (missing) return [missing.reason || `Not ${GOOD.exec(missing.type)[1].toLowerCase()}`, 'warn', true];
  const good = conditions.find(c => c.status === 'True' && GOOD.test(c.type));
  if (!good) return null;
  const word = GOOD.exec(good.type)[1];
  return [word === 'ReconcileSuccess' ? 'Reconciled' : word, 'good', true];
}

export const statusOf = item => readStatus(item).slice(0, 2);
// The tone of a row of a kind Rubban has no rules of its own for: that of its status, when it is known.
export const statusTone = item => { const [, tone, known] = readStatus(item); return known ? tone : ''; };

// [word, tone, known]: known is false for a word of the kind's own that says nothing here.
function readStatus(item) {
  const ready = (item.status?.conditions || []).find(condition => condition.type === 'Ready' || condition.type === 'Available' || condition.type === 'Complete');
  if (item.metadata?.deletionTimestamp) return ['Terminating', 'warn', true];
  const containers = [...(item.status?.initContainerStatuses || []), ...(item.status?.containerStatuses || [])];
  const problem = containers.map(c => c.state?.waiting?.reason || (c.state?.terminated && c.state.terminated.exitCode !== 0 ? c.state.terminated.reason || 'Error' : '')).find(reason => reason && !['ContainerCreating', 'PodInitializing'].includes(reason));
  if (problem) return [problem, /BackOff|Err|Error|OOMKilled|Invalid/.test(problem) ? 'bad' : 'warn', true];
  if (item.status?.phase === 'Running' && containers.length && containers.some(c => !c.ready)) return ['Running · not ready', 'warn', true];
  if (item.status?.phase) return inWords(item.status.phase);
  // A node (it has nodeInfo) in the words of the Nodes list: "NodeStatusUnknown" in amber said less, and
  // more mildly, than the red "NotReady · no heartbeat" beside it.
  if (ready && ready.type === 'Ready' && item.status?.nodeInfo) return ready.status === 'True' ? ['Ready', 'good', true] : [ready.status === 'Unknown' ? 'NotReady · no heartbeat' : 'NotReady', 'bad', true];
  if (ready) return [ready.status === 'True' ? 'Ready' : ready.reason || 'Not ready', ready.status === 'True' ? 'good' : 'warn', true];
  if (item.spec?.suspend) return ['Suspended', 'warn', true];
  // Argo CD's health: Degraded and Missing are red, as in its Health badge and on Problems.
  if (item.status?.health?.status) { const health = item.status.health.status; return [health, health === 'Healthy' ? 'good' : ['Degraded', 'Missing'].includes(health) ? 'bad' : 'warn', true]; }
  if (typeof item.status?.state === 'string' && item.status.state) return inWords(item.status.state);
  const told = Array.isArray(item.status?.conditions) ? fromConditions(item.status.conditions) : null;
  if (told) return told;
  return ['—', '', false];
}
