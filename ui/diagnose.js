// Plain-language diagnosis of why a pod (or a workload's pods) is not healthy: what is wrong, the
// most likely cause and what to do next. Pure: works on Kubernetes objects and events, no DOM.
import { parseCPU, parseMemory, formatCPU, formatBytes, eventLastSeen } from './format.js';
import { schedulingReasons, reasonLine } from './scheduling.js';

const SIGNALS = { 137: 'SIGKILL', 143: 'SIGTERM', 139: 'SIGSEGV', 134: 'SIGABRT' };
// "35 s", "12 min", "3 h", "2 days": how long, in the Diagnosis's words.
export function elapsedText(ms) {
  if (!Number.isFinite(ms)) return '';
  const s = Math.max(0, Math.round(ms / 1000));
  return s < 90 ? `${s} s` : s < 5400 ? `${Math.round(s / 60)} min` : s < 172800 ? `${Math.round(s / 3600)} h` : `${Math.round(s / 86400)} days`;
}
const ago = (time, now) => { const text = elapsedText(now - new Date(time).getTime()); return text ? `${text} ago` : ''; };

// When the pods of a node that is down are evicted. The node controller taints the node NoExecute
// (unreachable when its kubelet stopped reporting, not-ready when it reports not ready), and each pod
// is evicted once it has tolerated that taint for its own tolerationSeconds (300 s unless the pod says
// otherwise; no limit when its toleration has none). `left` is in ms, negative once it ran out, null
// when the start is unknown or there is no limit.
export function evictionTiming(pod, node, now = Date.now()) {
  const ready = (node?.status?.conditions || []).find(c => c.type === 'Ready');
  const unreachable = !node || !ready || ready.status === 'Unknown';
  const key = unreachable ? 'node.kubernetes.io/unreachable' : 'node.kubernetes.io/not-ready';
  const taint = (node?.spec?.taints || []).find(t => t.key === key && t.effect === 'NoExecute');
  const toleration = (pod?.spec?.tolerations || []).find(t => (t.key === key || (!t.key && t.operator === 'Exists')) && (!t.effect || t.effect === 'NoExecute'));
  const seconds = toleration ? (toleration.tolerationSeconds ?? null) : 300;
  const podSince = (pod?.status?.conditions || []).find(c => c.type === 'Ready' && c.reason === 'NodeNotReady')?.lastTransitionTime;
  const start = Date.parse(taint?.timeAdded || ready?.lastTransitionTime || podSince || '');
  return { unreachable, seconds, left: seconds === null || !Number.isFinite(start) ? null : start + seconds * 1000 - now };
}
// The sentence, in words that read right for one pod or a folded row of many (U-003): `subject` is
// "Pods" on a pod's card, "Its pods" on a node's.
export function evictionText({ unreachable, seconds, left }, { subject = 'Pods', controllers = 'their controller creates' } = {}) {
  const what = unreachable ? 'an unreachable node' : 'a node that is not ready';
  const replace = `${controllers} replacements on other nodes`;
  if (seconds === null) return `${subject} tolerate ${what} with no time limit, so they are not evicted: they stay until the node returns.`;
  if (left === null) return `${subject} are evicted ${seconds} s after the node became ${unreachable ? 'unreachable' : 'not ready'}, and ${replace}.`;
  if (left > 0) return `${subject} tolerate ${what} for ${seconds} s: they are evicted in about ${elapsedText(left)}, and ${replace}.`;
  const due = `${subject} tolerate ${what} for ${seconds} s, which ran out ${elapsedText(-left)} ago, so they should have been evicted by now.`;
  return unreachable ? `${due} A node that cannot report cannot confirm the deletion: evicted pods stay listed as Terminating until the node returns or they are force-deleted.` : due;
}

// What an exit code usually means, as a hint.
export function exitHint(code, reason, limits = {}) {
  if (reason === 'OOMKilled') return `The container used more memory than its limit${limits.memory ? ` (${limits.memory})` : ''} and was killed. Raise the memory limit or find the leak.`;
  if (code === 137) return 'Killed with SIGKILL: usually out of memory, or a liveness probe that kept failing so the kubelet restarted it.';
  if (code === 143) return 'Stopped with SIGTERM: something asked it to shut down (a failing liveness probe, a rollout or a node drain).';
  if (code === 139) return 'Segmentation fault (SIGSEGV) inside the process: a bug or an incompatible native library in the image.';
  if (code === 126) return 'The command exists but cannot be executed: check its permissions and the image architecture.';
  if (code === 127) return 'The command was not found in the image: check `command`/`args` and the image entrypoint.';
  if (code === 0) return 'The process finished successfully, but this workload expects it to keep running. Check the command, or use a Job for one-off work.';
  if (code === 1 || code === 2) return 'The application exited with an error. Its own log output from the run that crashed usually says why.';
  return code !== undefined ? `Exited with code ${code}${SIGNALS[code] ? ` (${SIGNALS[code]})` : ''}. The logs of the previous run usually say why.` : '';
}

function imagePullHint(message = '', image = '') {
  const tag = image.includes('@') ? image.split('@')[1] : image.includes(':') && !image.endsWith(':') ? image.slice(image.lastIndexOf(':') + 1) : 'latest';
  const repo = image.includes('@') ? image.split('@')[0] : image.includes(':') ? image.slice(0, image.lastIndexOf(':')) : image;
  if (/not found|manifest unknown|does not exist|no such manifest/i.test(message)) return `The tag \`${tag}\` does not exist in \`${repo}\`. Fix the tag, or roll back to the previous revision.`;
  if (/unauthorized|denied|authentication required|403|401/i.test(message)) return 'The registry refused the pull: add or fix `imagePullSecrets` for this registry, or check the image path.';
  if (/no such host|i\/o timeout|dial tcp|connection refused|TLS handshake/i.test(message)) return 'The nodes cannot reach the registry: check the registry address, DNS, the network path and any proxy.';
  if (/toomanyrequests|rate limit/i.test(message)) return 'The registry is rate-limiting pulls: authenticate, or use a mirror.';
  return 'Check the image name and tag, and that the nodes can reach and authenticate to the registry.';
}

// Why the runtime could not start a container's process, from the runtime's own message (StartError,
// RunContainerError, CreateContainerError) or the process's "exec format error".
function startHint(message = '') {
  const target = message.match(/exec:? "?([^":\s]+)"?:/)?.[1];
  const name = target ? `\`${target}\`` : 'The command';
  if (/executable file not found in \$PATH/i.test(message)) return `${name} is not on the PATH inside the image. Check \`command\` and \`args\`, or that the image installs it.`;
  if (/exec format error/i.test(message)) return 'The program was built for another CPU architecture than the node (for example an arm64 image on amd64 nodes). Use a multi-architecture image, or one built for the node.';
  if (/unable to start container process|exec:/i.test(message) && /no such file or directory/i.test(message)) return `${name} does not exist in the image. Check \`command\` and \`args\`, the image entrypoint and the working directory.`;
  if (/unable to start container process|exec:/i.test(message) && /permission denied/i.test(message)) return `${name} exists but cannot be executed: make it executable in the image (chmod +x), or check \`runAsUser\` and whether it sits on a read-only or noexec mount.`;
  return '';
}
const runtimeText = message => message.replace(/^.*unable to start container process: /, '').replace(/: unknown$/, '');

const requestsOf = pod => {
  let cpu = 0; let memory = 0;
  for (const c of pod.spec?.containers || []) { cpu += parseCPU(c.resources?.requests?.cpu) || 0; memory += parseMemory(c.resources?.requests?.memory) || 0; }
  for (const c of pod.spec?.initContainers || []) { cpu = Math.max(cpu, parseCPU(c.resources?.requests?.cpu) || 0); memory = Math.max(memory, parseMemory(c.resources?.requests?.memory) || 0); }
  return { cpu, memory };
};

function schedulingFinding(pod, condition, nodes) {
  const message = condition?.message || '';
  const hints = [];
  const want = requestsOf(pod);
  const largest = (nodes || []).reduce((best, node) => ({ cpu: Math.max(best.cpu, parseCPU(node.status?.allocatable?.cpu) || 0), memory: Math.max(best.memory, parseMemory(node.status?.allocatable?.memory) || 0) }), { cpu: 0, memory: 0 });
  if (/Insufficient cpu/i.test(message)) hints.push(largest.cpu && want.cpu > largest.cpu ? `It requests ${formatCPU(want.cpu)} of CPU, but the largest node has only ${formatCPU(largest.cpu)} allocatable: no node can ever fit it. Lower the CPU request, or add a bigger node.` : `It requests ${formatCPU(want.cpu)} of CPU and no node has that much free. Lower the request, free capacity or add nodes.`);
  if (/Insufficient memory/i.test(message)) hints.push(largest.memory && want.memory > largest.memory ? `It requests ${formatBytes(want.memory)} of memory, but the largest node has only ${formatBytes(largest.memory)} allocatable. Lower the memory request, or add a bigger node.` : `It requests ${formatBytes(want.memory)} of memory and no node has that much free.`);
  if (/untolerated taint|had taint/i.test(message)) hints.push('Some nodes carry taints this pod does not tolerate: add a matching toleration, or schedule it elsewhere.');
  if (/didn't match Pod's node affinity|node selector|node\(s\) didn't match/i.test(message)) hints.push('Its nodeSelector or node affinity matches no available node: check the labels it asks for.');
  if (/unbound immediate PersistentVolumeClaims|persistentvolumeclaim .* not found|volume node affinity/i.test(message)) hints.push('It waits for a volume: the PersistentVolumeClaim is not bound (check its StorageClass) or the volume lives in another zone.');
  if (/didn't have free ports|port/i.test(message) && /free ports/i.test(message)) hints.push('It needs a host port that is already taken on every node.');
  if (/Too many pods/i.test(message)) hints.push('The nodes are at their pod limit: add nodes or raise maxPods.');
  // The scheduler's own reasons, one plain line each with how many nodes it rules out, and the one
  // change that would help most. A request no node can ever fit stays first: nothing else matters then.
  const parsed = schedulingReasons(message);
  if (parsed?.reasons.length) {
    const never = hints.filter(h => /no node can ever fit|but the largest node has only/.test(h));
    const lines = parsed.reasons.map(reason => reasonLine(reason, parsed.total));
    hints.length = 0;
    hints.push(...never, ...lines);
    if (parsed.advice && !never.length) hints.push(parsed.advice);
  }
  if (!hints.length) hints.push('The scheduler could not place it yet. Its message above names the reason for each node.');
  return { tone: 'bad', code: 'unschedulable', title: 'Cannot be scheduled', text: message || 'No node can run this pod.', hints, actions: ['events'] };
}

// Why a scheduled pod has not started, from its newest events: a volume that cannot be attached or
// mounted, or a pod network (sandbox) that cannot be set up. An event that was followed by progress
// (an image pull, a started container) no longer counts.
const STARTUP_FAILURES = new Set(['FailedMount', 'FailedAttachVolume', 'FailedCreatePodSandBox']);
const STARTUP_PROGRESS = new Set(['Pulling', 'Pulled', 'Created', 'Started']);
function startupFinding(recent) {
  const event = recent.find(e => STARTUP_FAILURES.has(e.reason) || STARTUP_PROGRESS.has(e.reason));
  if (!event || !STARTUP_FAILURES.has(event.reason)) return null;
  const message = event.message || '';
  if (event.reason === 'FailedCreatePodSandBox') {
    const hint = /no IP addresses available|failed to assign an IP address|IP address(es)? (are )?exhausted/i.test(message)
      ? 'The node has no free pod IP addresses left. Remove finished pods from it, or ask the cluster administrator to give the node or its subnet more addresses.'
      : 'The node\'s network plugin (CNI) failed to set up the pod. That is a node or cluster problem, not the app: other new pods on the same node usually fail the same way. Tell the cluster administrator; the message names the plugin.';
    return { tone: 'bad', code: 'sandbox', title: 'The pod network cannot be set up', text: message, hints: [hint], actions: ['events'] };
  }
  const missing = message.match(/(secret|configmap) "([^"]+)" not found/i);
  const claim = message.match(/persistentvolumeclaim "([^"]+)" not found/i);
  const hint = missing ? `Create the ${missing[1].toLowerCase()} \`${missing[2]}\` in this namespace, or fix the volume that refers to it.`
    : claim ? `Create the PersistentVolumeClaim \`${claim[1]}\`, or fix the claim name in the pod spec.`
    : /Multi-Attach/i.test(message) ? 'The disk is still attached to another node, and a ReadWriteOnce volume can be attached to only one node at a time. This clears once the old pod on that node is gone; if that pod is stuck terminating, delete it.'
    : 'The storage driver did not attach or mount the volume in time. The events of the PersistentVolumeClaim and of the node usually say why: a volume in another zone, a storage quota, or a CSI driver that is not running.';
  return { tone: 'bad', code: 'volume', title: 'A volume cannot be mounted', text: message, hints: [hint], actions: missing || claim ? ['events', 'yaml'] : ['events'] };
}

// A pod in phase Failed is final: nothing starts its containers again. In words that read right for one pod
// or a folded row of many.
const notStartedAgain = pod => `A pod that has ended is not started again${(pod.metadata?.ownerReferences || []).length ? ': its controller creates a replacement, and the ended one stays listed until it is deleted.' : ', and without a controller nothing replaces it.'}`;
// What the kubelet says ended a failed pod (status.reason), when that was not the containers themselves, or null.
function endedFinding(pod) {
  const { reason, message } = pod.status;
  if (['Terminated', 'Shutdown', 'NodeShutdown'].includes(reason)) return { tone: 'warn', code: 'node-shutdown', title: 'Ended by a node shutdown', text: message || 'Its node was shutting down.', hints: [`Its node was shutting down: a spot node taken back, an upgrade, a reboot. ${notStartedAgain(pod)}`], actions: ['events'] };
  if (reason !== 'DeadlineExceeded') return null;
  const limit = pod.spec?.activeDeadlineSeconds;
  return { tone: 'bad', code: 'pod-deadline', title: 'Stopped at its deadline', text: `${message || 'The pod was active longer than its deadline'}${limit ? ` (activeDeadlineSeconds: ${limit} s)` : ''}`, hints: [`Make the work finish sooner, or raise activeDeadlineSeconds. ${notStartedAgain(pod)}`], actions: ['events'] };
}

// Findings for one pod, worst first. `events` are the pod's own events (any order).
export function diagnosePod(pod, { events = [], nodes = [], now = Date.now() } = {}) {
  if (!pod?.status) return [];
  const findings = [];
  const status = pod.status;
  const containers = pod.spec?.containers || [];
  const specOf = name => [...containers, ...(pod.spec?.initContainers || [])].find(c => c.name === name) || {};
  const statuses = [...(status.initContainerStatuses || []).map(s => ({ ...s, init: true })), ...(status.containerStatuses || [])];
  const recent = [...events].sort((a, b) => new Date(eventLastSeen(b) || 0) - new Date(eventLastSeen(a) || 0));
  // The node controller marks the pods of a node that stopped reporting not ready (reason NodeNotReady):
  // the node is the cause, and readiness advice about the app would send the user the wrong way.
  const podReadyCondition = (status.conditions || []).find(c => c.type === 'Ready');
  if (podReadyCondition?.status === 'False' && podReadyCondition.reason === 'NodeNotReady' && status.phase !== 'Failed' && status.phase !== 'Succeeded') {
    const nodeName = pod.spec?.nodeName || 'its node';
    const node = nodes.find(n => n.metadata?.name === pod.spec?.nodeName);
    const nodeReady = (node?.status?.conditions || []).find(c => c.type === 'Ready');
    const gone = !node || !nodeReady || nodeReady.status === 'Unknown';
    return [{ tone: 'bad', code: 'pod-node-down', title: `Its node ${nodeName} ${node && !gone ? 'is not ready' : node ? 'stopped reporting' : 'is not ready'}`,
      text: nodeReady ? `${nodeReady.message || nodeReady.reason}${nodeReady.lastTransitionTime ? ` (${ago(nodeReady.lastTransitionTime, now)})` : ''}` : `The node controller marked this pod not ready because ${nodeName} is not ready.`,
      hints: [`The app may still be running there, but nothing reaches it. ${evictionText(evictionTiming(pod, node, now))}`],
      actions: ['events'], ...(node ? { open: { resource: 'nodes', item: node, label: `Open node ${nodeName}` } } : {}) }];
  }
  if (status.reason === 'Evicted') findings.push({ tone: 'bad', code: 'evicted', title: 'Evicted from its node', text: status.message || 'The kubelet evicted this pod.', hints: ['Evictions usually mean the node ran short of memory or disk. The pod is not restarted; its controller creates a replacement elsewhere.'], actions: ['events'] });
  const preempted = (status.conditions || []).find(c => c.type === 'DisruptionTarget' && c.status === 'True' && c.reason === 'PreemptionByScheduler');
  const preemptedEvent = recent.find(e => e.reason === 'Preempted');
  if (preempted || preemptedEvent) findings.push({ tone: 'warn', code: 'preempted', title: 'Removed for a higher-priority pod', text: preemptedEvent?.message || preempted.message || 'The scheduler preempted this pod.', hints: ['The scheduler removed this pod to make room for a pod with a higher priority. Its controller creates a replacement, which may have to wait for room. Give this workload a higher PriorityClass, or add capacity.'], actions: ['events'] });
  const final = status.phase === 'Failed' || status.phase === 'Succeeded';
  const ended = status.phase === 'Failed' ? endedFinding(pod) : null;
  if (ended) findings.push(ended);
  const livenessKill = recent.find(e => (e.reason === 'Unhealthy' && /Liveness probe/i.test(e.message || '')) || (e.reason === 'Killing' && /failed liveness probe/i.test(e.message || '')));
  const livenessFailure = recent.find(e => e.reason === 'Unhealthy' && /Liveness probe/i.test(e.message || ''));
  for (const cs of statuses) {
    const waiting = cs.state?.waiting; const terminated = cs.state?.terminated;
    // The containers of a pod that was preempted, evicted or ended were killed by that: their exit is not
    // the app's fault.
    if ((preempted || preemptedEvent || status.reason === 'Evicted' || ended) && terminated) continue;
    // Between two restarts a crash-looping container shows as terminated: that run is the one to explain.
    const restarting = !final && terminated && terminated.exitCode !== 0 && pod.spec?.restartPolicy !== 'Never' && pod.spec?.restartPolicy !== 'OnFailure';
    const last = restarting ? terminated : cs.lastState?.terminated;
    const spec = specOf(cs.name);
    const label = `${cs.init ? 'Init container' : 'Container'} ${cs.name}`;
    const startMessage = (waiting && /RunContainerError|CreateContainerError/.test(waiting.reason) ? waiting.message : (waiting?.reason === 'CrashLoopBackOff' || restarting) ? last?.message : '') || '';
    if (waiting && /ImagePullBackOff|ErrImagePull|InvalidImageName/.test(waiting.reason)) {
      findings.push({ tone: 'bad', code: 'image', container: cs.name, title: 'Image cannot be pulled', text: `${label} cannot pull \`${cs.image || spec.image}\`${waiting.message ? `: ${waiting.message.replace(/^Back-off pulling image "[^"]+": ?/, '')}` : '.'}`, hints: [imagePullHint(waiting.message, cs.image || spec.image || '')], actions: ['events', 'rollback'] });
    } else if (startHint(startMessage)) {
      findings.push({ tone: 'bad', code: 'start', container: cs.name, title: 'The container cannot start', text: `${label} cannot start${cs.restartCount ? ` and has restarted ${cs.restartCount} time${cs.restartCount === 1 ? '' : 's'}` : ''}: ${runtimeText(startMessage)}`, hints: [startHint(startMessage)], actions: ['events', 'yaml'] });
    } else if (waiting && /CreateContainerConfigError|CreateContainerError/.test(waiting.reason)) {
      const msg = waiting.message || '';
      const missing = msg.match(/(secret|configmap) "([^"]+)" not found/i);
      const key = msg.match(/couldn't find key (\S+) in (Secret|ConfigMap) [^/]+\/(\S+)/i);
      findings.push({ tone: 'bad', code: 'config', container: cs.name, title: 'Configuration is missing', text: `${label} cannot start: ${msg || waiting.reason}.`, hints: [missing ? `Create the ${missing[1]} \`${missing[2]}\` in this namespace, or fix the reference to it.` : key ? `Add the key \`${key[1]}\` to ${key[2]} \`${key[3]}\`, or fix the reference.` : 'A referenced ConfigMap, Secret or key is missing, or the container command is invalid.'], actions: ['events', 'yaml'] });
    } else if (waiting?.reason === 'CrashLoopBackOff' || restarting) {
      const code = last?.exitCode;
      const finished = last?.finishedAt ? ago(last.finishedAt, now) : '';
      const limits = { memory: spec.resources?.limits?.memory };
      findings.push({ tone: 'bad', code: last?.reason === 'OOMKilled' ? 'oom' : 'crashloop', container: cs.name, title: last?.reason === 'OOMKilled' ? 'Out of memory, restarting' : 'Crash loop: the container keeps exiting',
        text: `${label}${last ? ` exited with code ${code}${last.reason ? ` (${last.reason})` : ''}${finished ? ` ${finished}` : ''}` : ' keeps failing'} and has restarted ${cs.restartCount} time${cs.restartCount === 1 ? '' : 's'}. Kubernetes waits longer before each restart.`,
        hints: [livenessKill && last?.reason !== 'OOMKilled' ? `The kubelet restarted it because its liveness probe failed${livenessFailure ? ` (\`${livenessFailure.message}\`)` : ''}, not because the app stopped on its own. Give the app more time to answer (initialDelaySeconds, failureThreshold), or fix the probe.` : '', exitHint(code, last?.reason, limits)].filter(Boolean), actions: ['previous-logs', 'events'] });
    } else if (terminated && terminated.exitCode !== 0 && pod.spec?.restartPolicy !== 'Always') {
      findings.push({ tone: 'bad', code: 'failed', container: cs.name, title: 'Container failed', text: `${label} exited with code ${terminated.exitCode}${terminated.reason ? ` (${terminated.reason})` : ''}${terminated.message ? `: ${terminated.message}` : ''}.`, hints: [exitHint(terminated.exitCode, terminated.reason, { memory: spec.resources?.limits?.memory })].filter(Boolean), actions: ['logs', 'events'] });
    } else if (last?.reason === 'OOMKilled' && cs.restartCount > 0) {
      findings.push({ tone: 'warn', code: 'oom-past', container: cs.name, title: 'Was killed for using too much memory', text: `${label} was OOM-killed ${last.finishedAt ? ago(last.finishedAt, now) : 'earlier'} and restarted (${cs.restartCount} restarts so far).`, hints: [exitHint(137, 'OOMKilled', { memory: spec.resources?.limits?.memory })], actions: ['previous-logs'] });
    } else if (status.phase === 'Running' && !cs.init && cs.state?.running && !cs.ready) {
      const probe = recent.find(e => e.reason === 'Unhealthy' && /Readiness probe/i.test(e.message || ''));
      const hints = [];
      const readiness = spec.readinessProbe;
      const port = readiness?.tcpSocket?.port ?? readiness?.httpGet?.port ?? readiness?.grpc?.port;
      const ports = (spec.ports || []);
      if (port !== undefined && ports.length && !ports.some(p => p.containerPort === port || p.name === port)) hints.push(`The readiness probe checks port ${port}, but the container declares ${ports.map(p => `${p.containerPort}${p.name ? ` (${p.name})` : ''}`).join(', ')}. Point the probe at the port the app listens on.`);
      if (!hints.length) hints.push(readiness ? 'The app is running but its readiness probe fails, so the Service sends it no traffic. Check the probe path and port, and the app logs.' : 'The container is running but not ready yet.');
      findings.push({ tone: 'warn', code: 'not-ready', container: cs.name, title: 'Running, but not ready', text: probe ? `${label}: ${probe.message}` : `${label} is running but not ready.`, hints, actions: ['events', 'logs'] });
    }
    // Liveness probe failures that cause restarts.
    const liveness = recent.find(e => e.reason === 'Unhealthy' && /Liveness probe/i.test(e.message || '') && (e.message || '').length);
    if (liveness && !final && cs.restartCount > 0 && !findings.some(f => f.container === cs.name && f.code === 'crashloop')) findings.push({ tone: 'warn', code: 'liveness', container: cs.name, title: 'Liveness probe restarts it', text: liveness.message, hints: ['The kubelet restarts the container when this probe fails. Give the app more time (initialDelaySeconds, failureThreshold) or fix the probe.'], actions: ['events', 'previous-logs'] });
  }
  if (status.phase === 'Failed' && !findings.some(f => f.code !== 'oom-past')) {
    const exits = statuses.filter(cs => cs.state?.terminated).map(({ name, state: { terminated: { exitCode, reason } } }) => `Container ${name} exited with code ${exitCode}${reason ? ` (${reason})` : ''}.`);
    findings.push({ tone: 'bad', code: 'ended', title: 'The pod failed and is not started again', text: status.reason ? `${status.reason}${status.message ? `: ${status.message}` : ''}` : exits.join(' ') || 'Kubernetes gives no reason.', hints: [notStartedAgain(pod)], actions: ['events'] });
  }
  if (status.phase === 'Pending') {
    const scheduled = (status.conditions || []).find(c => c.type === 'PodScheduled');
    if (scheduled?.status === 'False') findings.push(schedulingFinding(pod, scheduled, nodes));
    else if (!findings.length && statuses.some(cs => cs.init && cs.state?.running)) {
      const cs = statuses.find(c => c.init && c.state?.running);
      const since = cs.state.running.startedAt ? elapsedText(now - new Date(cs.state.running.startedAt).getTime()) : '';
      findings.push({ tone: 'warn', code: 'init-running', container: cs.name, title: 'Waiting for an init container', text: `Init container ${cs.name} has been running${since ? ` for ${since}` : ''}; the app containers start only after it finishes.`, hints: ['Its logs show what it is waiting for, often a database or another service it cannot reach yet.'], actions: ['logs', 'events'] });
    } else if (!findings.length && startupFinding(recent)) findings.push(startupFinding(recent));
    else if (!findings.length) {
      const pulling = recent.find(e => e.reason === 'Pulling');
      findings.push({ tone: 'warn', code: 'starting', title: 'Starting', text: pulling ? pulling.message : 'Containers are being created.', hints: ['If this takes long, look at the events: a large image, a slow registry or a volume that cannot attach are common causes.'], actions: ['events'] });
    }
  }
  const rank = { bad: 0, warn: 1 };
  return findings.sort((a, b) => (rank[a.tone] ?? 2) - (rank[b.tone] ?? 2));
}

// A workload's diagnosis: the distinct problems of its pods, with how many pods have each.
export function diagnosePods(pods, { eventsByPod = new Map(), nodes = [], now = Date.now() } = {}) {
  const groups = new Map();
  for (const pod of pods) {
    for (const finding of diagnosePod(pod, { events: eventsByPod.get(pod.metadata?.name) || [], nodes, now })) {
      const key = `${finding.code}|${finding.container || ''}|${finding.title}`;
      const group = groups.get(key) || { ...finding, pods: [] };
      group.pods.push(pod.metadata?.name);
      groups.set(key, group);
    }
  }
  return [...groups.values()].sort((a, b) => (a.tone === b.tone ? b.pods.length - a.pods.length : a.tone === 'bad' ? -1 : 1));
}

// Why a workload has fewer pods than it asks for although none of its pods is failing: the controller
// is refused when it creates them (quota, Pod Security, an admission webhook, a missing service
// account, a LimitRange), or a Job gave up. `events` are the namespace's events (any order).
const ownEvent = (resource, item) => event => {
  const ref = event.involvedObject || {};
  if (item.metadata?.uid && ref.uid === item.metadata.uid) return true;
  // By name only within its own namespace: Problems passes the FailedCreate events of every namespace,
  // and the same Deployment name in staging and prod is common.
  const namespace = ref.namespace ?? event.metadata?.namespace;
  if (namespace !== undefined && namespace !== (item.metadata?.namespace ?? namespace)) return false;
  const name = item.metadata?.name || '';
  return resource === 'deployments' && ref.kind === 'ReplicaSet' && new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}-[a-z0-9]+$`).test(ref.name || '');
};

function failedCreateHint(message) {
  const quota = message.match(/exceeded quota: ([^,\s]+)(?:, (requested: .*))?$/);
  if (quota) return `The namespace's ResourceQuota \`${quota[1]}\` is used up${quota[2] ? `: ${quota[2].replace(/: /g, ' ')}` : ''}. Lower the template's requests or limits, scale something else down, or ask for a bigger quota.`;
  const security = message.match(/violates PodSecurity "([^"]+)": (.*)$/);
  if (security) return `The namespace enforces the Pod Security level \`${security[1]}\`, and the pod template breaks it: ${security[2]}. Change the securityContext in the template.`;
  const webhook = message.match(/admission webhook "([^"]+)" denied the request:? ?(.*)$/);
  if (webhook) return `The admission webhook \`${webhook[1]}\` refused the pods${webhook[2] ? `: ${webhook[2]}` : ''}. Change the template to meet the policy, or ask its owners for an exception.`;
  const account = message.match(/serviceaccount "([^"]+)" not found/i);
  if (account) return `The ServiceAccount \`${account[1]}\` does not exist in this namespace. Create it, or fix \`serviceAccountName\` in the template.`;
  if (/(maximum|minimum) (cpu|memory|ephemeral-storage) usage per (Container|Pod)|must specify (limits|requests)/i.test(message)) return 'A LimitRange in this namespace refuses the template\'s requests or limits. Bring them within the range the message names.';
  return 'The controller cannot create pods; the message says what refused them.';
}

// The refusal of a FailedCreate message in a few words, for a Problems row.
export function failedCreateReason(message = '') {
  const quota = message.match(/exceeded quota: ([^,\s]+)/);
  if (quota) return `exceeded quota: ${quota[1]}`;
  const security = message.match(/violates PodSecurity "([^"]+)"/);
  if (security) return `violates Pod Security "${security[1]}"`;
  const webhook = message.match(/admission webhook "([^"]+)" denied the request/);
  if (webhook) return `admission webhook "${webhook[1]}" denied the request`;
  const account = message.match(/serviceaccount "([^"]+)" not found/i);
  if (account) return `ServiceAccount "${account[1]}" not found`;
  const limit = message.match(/((maximum|minimum) [\w-]+ usage per (Container|Pod) is [^,]+, but (limit|request) is \S+)/);
  if (limit) return limit[1];
  return message.replace(/^Error creating: /, '').replace(/^pods "[^"]*" is forbidden: /, '').slice(0, 160);
}

export function diagnoseWorkload(resource, item, { events = [], now = Date.now() } = {}) {
  const findings = [];
  if (resource === 'jobs') {
    const failed = (item.status?.conditions || []).find(c => c.type === 'Failed' && c.status === 'True');
    if (failed?.reason === 'BackoffLimitExceeded') {
      const count = item.status?.failed ?? 0;
      findings.push({ tone: 'bad', code: 'job-backoff', title: 'The Job gave up after too many failures', text: `${failed.message || 'Job has reached the specified backoff limit'}: ${count} pod${count === 1 ? '' : 's'} failed; the backoff limit is ${item.spec?.backoffLimit ?? 6}.`, hints: ['Every try failed, and a failed Job is not retried. The logs of a failed pod say why; fix the cause and run the Job again.'], actions: ['logs', 'events'] });
    } else if (failed?.reason === 'DeadlineExceeded') {
      const limit = item.spec?.activeDeadlineSeconds;
      findings.push({ tone: 'bad', code: 'job-deadline', title: 'The Job ran out of time', text: `${failed.message || 'Job was active longer than specified deadline'}${limit ? ` (activeDeadlineSeconds: ${limit} s)` : ''}. Kubernetes stopped its pods.`, hints: ['Make the work finish sooner, or raise activeDeadlineSeconds.'], actions: ['logs', 'events'] });
    } else if (failed) {
      findings.push({ tone: 'bad', code: 'job-failed', title: 'The Job failed', text: `${failed.reason ? `${failed.reason}: ` : ''}${failed.message || 'The Job failed.'}`, hints: ['The logs and events of its pods say why.'], actions: ['logs', 'events'] });
    }
  }
  const mine = events.filter(ownEvent(resource, item)).filter(e => e.reason === 'FailedCreate' || e.reason === 'SuccessfulCreate');
  const newest = mine.sort((a, b) => new Date(b.lastTimestamp || b.eventTime || 0) - new Date(a.lastTimestamp || a.eventTime || 0))[0];
  if (newest?.reason === 'FailedCreate') {
    const message = newest.message || '';
    const quota = message.match(/exceeded quota: ([^,\s]+)/)?.[1];
    findings.push({ ...(quota ? { quota } : {}), tone: 'bad', code: 'failed-create', title: 'Pods cannot be created', text: `${newest.involvedObject?.kind === 'ReplicaSet' ? `ReplicaSet ${newest.involvedObject.name}: ` : ''}${message}${newest.lastTimestamp ? ` (${ago(newest.lastTimestamp, now)})` : ''}`, hints: [failedCreateHint(message)], actions: ['events', 'yaml'] });
  }
  return findings;
}


// Why something that was deleted is still there, from its own fields only. pods: the pods of the
// claim's namespace (for a claim); node: the pod's node (for a pod).
export function diagnoseDeletion(resource, item, { node = null, pods = [], now = Date.now() } = {}) {
  const deletedAt = item?.metadata?.deletionTimestamp;
  if (!deletedAt) return [];
  const due = new Date(deletedAt).getTime();
  const finalizers = item.metadata.finalizers || [];
  const quoted = list => list.map(name => `\`${name}\``).join(', ');
  if (resource === 'pods') {
    const grace = item.metadata.deletionGracePeriodSeconds ?? item.spec?.terminationGracePeriodSeconds ?? 30;
    const ready = (node?.status?.conditions || []).find(c => c.type === 'Ready');
    if (node && ready?.status !== 'True') {
      return [{ tone: 'bad', code: 'deleting-node', title: 'Deleting, but its node is not ready', text: `The pod was deleted, but its node ${node.metadata?.name} is not ready${ready?.message ? ` (${ready.message})` : ''}.`, hints: ['Only the node\'s kubelet confirms that the containers have stopped, so the pod stays listed until the node reports back, or until the Node object is deleted.'], actions: ['events'] }];
    }
    if (now < due) {
      const running = (item.status?.containerStatuses || []).filter(cs => cs.state?.running).map(cs => cs.name);
      return [{ tone: 'warn', code: 'deleting-grace', title: 'Stopping', text: `Deleted, and still inside its grace period of ${grace} s: ${Math.ceil((due - now) / 1000)} s left before the kubelet kills what is still running.`, hints: [running.length ? `${quoted(running)} ${running.length === 1 ? 'is' : 'are'} still running: a preStop hook or the app's own shutdown is taking its time.` : 'Its containers have stopped; the kubelet is cleaning up.'], actions: ['logs', 'events'] }];
    }
    if (finalizers.length) {
      return [{ tone: 'bad', code: 'deleting-finalizers', title: 'Held by finalizers', text: `Its grace period ended ${elapsedText(now - due)} ago, but the pod has finalizers, so it is not removed.`, hints: [`${quoted(finalizers)}: the controller that added ${finalizers.length === 1 ? 'it has' : 'them has'} not released the pod. Check that controller; removing a finalizer by hand skips whatever it was guarding.`], actions: ['events', 'yaml'] }];
    }
    return [{ tone: 'warn', code: 'deleting-overdue', title: 'Deletion overdue', text: `Its grace period ended ${elapsedText(now - due)} ago and nothing holds it, but the kubelet${item.spec?.nodeName ? ` on ${item.spec.nodeName}` : ''} has not confirmed that it stopped.`, hints: ['The events of the pod and of its node usually say why (a container runtime that does not answer, a volume that will not unmount).'], actions: ['events'] }];
  }
  if (resource === 'namespaces') {
    const since = `Terminating for ${elapsedText(now - due)}.`;
    const condition = type => (item.status?.conditions || []).find(c => c.type === type && c.status === 'True');
    const out = [];
    const discovery = condition('NamespaceDeletionDiscoveryFailure');
    if (discovery) {
      const groups = [...(discovery.message || '').matchAll(/([a-z0-9.-]+\/v[0-9a-z]+): /g)].map(m => m[1]);
      out.push({ tone: 'bad', code: 'ns-discovery', title: 'An API the cluster cannot reach blocks the deletion', text: `${since} ${discovery.message}`, hints: [`An APIService that does not answer${groups.length ? ` (${groups.map(g => `\`${g}\``).join(', ')})` : ''} blocks the deletion of every namespace, not just this one: the namespace controller cannot list what is left. Fix or remove that APIService (\`kubectl get apiservices\` shows which is not Available).`], actions: ['events'] });
    }
    const failure = condition('NamespaceDeletionContentFailure');
    if (failure) out.push({ tone: 'bad', code: 'ns-failure', title: 'Some content could not be deleted', text: `${since} ${failure.message}`, hints: ['The message names the kinds that failed; their own events say why.'], actions: ['events'] });
    const content = condition('NamespaceContentRemaining');
    if (content) {
      // "persistentvolumeclaims. has 1 resource instances": resource, then its API group (empty for core).
      const kinds = [...(content.message || '').matchAll(/([a-z0-9-]+)\.([a-z0-9.-]*) has (\d+) resource instances/g)].map(m => `${m[1]}${m[2] ? `.${m[2]}` : ''}: ${m[3]}`);
      out.push({ tone: 'warn', code: 'ns-content', title: 'Objects are still inside', text: `${since} ${kinds.length ? `Still there: ${kinds.join(', ')}.` : content.message}`, hints: ['They are being deleted; when they do not go, their own finalizers hold them (see below).'], actions: ['events'] });
    }
    const held = condition('NamespaceFinalizersRemaining');
    if (held) out.push({ tone: 'warn', code: 'ns-finalizers', title: 'Finalizers hold objects inside', text: `${since} ${held.message}`, hints: ['Each finalizer belongs to a controller that has not finished; if that controller was uninstalled, nothing will ever remove it.'], actions: ['events'] });
    if (!out.length) out.push({ tone: 'warn', code: 'ns-terminating', title: 'Terminating', text: `${since}${(item.spec?.finalizers || []).length ? ` Namespace finalizers: ${quoted(item.spec.finalizers)}.` : ''}`, hints: ['The namespace controller reports no reason yet; its events may say more.'], actions: ['events'] });
    return out;
  }
  if (resource === 'persistentvolumeclaims') {
    if (!finalizers.includes('kubernetes.io/pvc-protection')) return finalizers.length ? [{ tone: 'warn', code: 'pvc-finalizers', title: 'Held by finalizers', text: `Deleting for ${elapsedText(now - due)}.`, hints: [`${quoted(finalizers)} still hold the claim.`], actions: ['events', 'yaml'] }] : [];
    const name = item.metadata.name;
    const users = pods.filter(p => p.metadata?.namespace === item.metadata.namespace && (p.spec?.volumes || []).some(v => v.persistentVolumeClaim?.claimName === name)).map(p => p.metadata.name);
    return [{ tone: 'warn', code: 'pvc-protection', title: 'Still in use', text: `Deleting for ${elapsedText(now - due)}. \`kubernetes.io/pvc-protection\` keeps a claim while a pod uses it, so its data is not pulled from under a running app.`, hints: [users.length ? `Mounted by ${quoted(users)}: the claim goes once ${users.length === 1 ? 'that pod is' : 'those pods are'} deleted.` : 'No pod mounts it now: the protection should be lifted within moments; if it stays, the events say why.'], actions: ['events'] }];
  }
  return [];
}
