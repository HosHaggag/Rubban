// The status word and tone of a list row ("Running" · good, "CrashLoopBackOff" · bad). Pure: no
// DOM, so it is unit tested and benchmarked in Node (scripts/bench-ui.mjs). It is cheap enough
// not to cache: computing it for 2,000 pods takes about half a millisecond, less than a per-object
// cache would cost to fill.

export function statusOf(item) {
  const ready = (item.status?.conditions || []).find(condition => condition.type === 'Ready' || condition.type === 'Available' || condition.type === 'Complete');
  if (item.metadata?.deletionTimestamp) return ['Terminating', 'warn'];
  const containers = [...(item.status?.initContainerStatuses || []), ...(item.status?.containerStatuses || [])];
  const problem = containers.map(c => c.state?.waiting?.reason || (c.state?.terminated && c.state.terminated.exitCode !== 0 ? c.state.terminated.reason || 'Error' : '')).find(reason => reason && !['ContainerCreating', 'PodInitializing'].includes(reason));
  if (problem) return [problem, /BackOff|Err|Error|OOMKilled|Invalid/.test(problem) ? 'bad' : 'warn'];
  if (item.status?.phase === 'Running' && containers.length && containers.some(c => !c.ready)) return ['Running · not ready', 'warn'];
  if (item.status?.phase) return [item.status.phase, ['Running', 'Active', 'Bound', 'Succeeded', 'Available'].includes(item.status.phase) ? 'good' : ['Failed', 'Lost'].includes(item.status.phase) ? 'bad' : 'warn'];
  // A node (it has nodeInfo) in the words of the Nodes list: "NodeStatusUnknown" in amber said less, and
  // more mildly, than the red "NotReady · no heartbeat" beside it.
  if (ready && ready.type === 'Ready' && item.status?.nodeInfo) return ready.status === 'True' ? ['Ready', 'good'] : [ready.status === 'Unknown' ? 'NotReady · no heartbeat' : 'NotReady', 'bad'];
  if (ready) return [ready.status === 'True' ? 'Ready' : ready.reason || 'Not ready', ready.status === 'True' ? 'good' : 'warn'];
  if (item.spec?.suspend) return ['Suspended', 'warn'];
  // Argo CD's health: Degraded and Missing are red, as in its Health badge and on Problems.
  if (item.status?.health?.status) { const health = item.status.health.status; return [health, health === 'Healthy' ? 'good' : ['Degraded', 'Missing'].includes(health) ? 'bad' : 'warn']; }
  return ['—', ''];
}
