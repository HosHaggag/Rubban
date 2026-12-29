import test from 'node:test';
import assert from 'node:assert/strict';
import { parse as parseYAML } from 'yaml';
import { MASK, createRedactor, redactText, sanitizeObject, toYAML, buildSnapshot, snapshotMarkdown, aiPrompt, splitDetails, snapshotFileName, logTargets, podSpecRefs, podsOf, podStatusText, sortEvents, fenced, cell, redactionTotal, AI_PROMPT_LIMIT } from './snapshot-core.js';

const NOW = Date.parse('2026-11-06T14:00:00Z');

test('redacts tokens, passwords in URLs, bearer headers, AWS keys, private keys and JWTs', () => {
  const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c';
  const cases = [
    ['connecting to postgres://app:hunter2@db.shop:5432/orders', 'postgres://app:‹redacted›@db.shop:5432/orders'],
    ['GET /api Authorization: Bearer abcdef0123456789', 'Authorization: Bearer ‹redacted›'],
    ['sent header bearer abcdefgh12345678xyz', 'bearer ‹redacted›'],
    ['key AKIAIOSFODNN7EXAMPLE loaded', 'key ‹redacted› loaded'],
    [`token ${jwt} accepted`, 'token ‹redacted› accepted'],
    ['DB_PASSWORD=s3cr3t-value other=1', 'DB_PASSWORD=‹redacted› other=1'],
    ['{"password": "two words", "user": "bob"}', '{"password": "‹redacted›", "user": "bob"}'],
    ["api_key: 'abc123def'", "api_key: '‹redacted›'"],
    ['GET /callback?code=1&token=abc123xyz&state=2', 'token=‹redacted›&state=2'],
    ['--client-secret=xyz789', '--client-secret=‹redacted›'],
    ['using ghp_0123456789abcdefghijABCDEFGHIJ0123456789', 'using ‹redacted›'],
    ['slack xoxb-1234567890-abcdefghij', 'slack ‹redacted›'],
  ];
  for (const [input, expected] of cases) {
    const { text, count } = redactText(input);
    assert.ok(text.includes(expected), `${input} → ${text}`);
    assert.ok(count >= 1, input);
  }
  const pem = 'before\n-----BEGIN RSA PRIVATE KEY-----\nMIIEow\nIBAAKC\n-----END RSA PRIVATE KEY-----\nafter';
  assert.equal(redactText(pem).text, `before\n${MASK}\nafter`);
  // Cut off by the tail: the rest of the text is masked.
  assert.equal(redactText('x\n-----BEGIN PRIVATE KEY-----\nMIIE').text, `x\n${MASK}`);
});

test('leaves ordinary text, references and placeholders alone', () => {
  for (const input of [
    'secretName: db-credentials',
    'Error: secret "db-creds" not found',
    'Token validation succeeded for user bob',
    'password: ""',
    'DB_PASSWORD=$(DB_PASSWORD_FROM_SECRET)',
    'tokens=512 used',
    'token_ttl=30s',
    'Back-off restarting failed container worker in pod checkout-worker-7d9c',
    'tokenPath: /var/run/secrets/token',
  ]) {
    const { text, count } = redactText(input);
    assert.equal(text, input);
    assert.equal(count, 0, input);
  }
});

test('counts every masked value once', () => {
  const r = createRedactor();
  r.text('password=a1b2c3 and token=zzz999');
  r.text('nothing here');
  r.text(`url https://u:p4ss@h/`);
  assert.equal(r.count, 3);
});

test('sanitizeObject drops managedFields and last-applied, keeps Secret keys only, masks env and args', () => {
  const pod = {
    apiVersion: 'v1', kind: 'Pod',
    metadata: { name: 'api-1', namespace: 'shop', labels: { app: 'api' }, managedFields: [{ manager: 'kubectl' }], annotations: { 'kubectl.kubernetes.io/last-applied-configuration': '{"secret":"x"}', note: 'dsn postgres://u:pw@db/x' } },
    spec: { containers: [{ name: 'api', image: 'shop/api:1.0', args: ['--password', 'hunter2', '--port', '8080', '--token=abc12345'], env: [{ name: 'DB_PASSWORD', value: 'hunter2' }, { name: 'LOG_LEVEL', value: 'debug' }, { name: 'API_TOKEN', valueFrom: { secretKeyRef: { name: 'api', key: 'token' } } }, { name: 'DATABASE_URL', value: 'postgres://shop:pw@db:5432/shop' }], volumeMounts: [{ name: 'creds', mountPath: '/etc/creds' }] }], volumes: [{ name: 'creds', secret: { secretName: 'db-credentials' } }] },
  };
  const r = createRedactor();
  const clean = sanitizeObject(pod, r);
  assert.equal(clean.metadata.managedFields, undefined);
  assert.equal(clean.metadata.annotations['kubectl.kubernetes.io/last-applied-configuration'], undefined);
  assert.equal(clean.metadata.annotations.note, `dsn postgres://u:${MASK}@db/x`);
  const container = clean.spec.containers[0];
  assert.deepEqual(container.args, ['--password', MASK, '--port', '8080', `--token=${MASK}`]);
  assert.equal(container.env[0].value, MASK);
  assert.equal(container.env[1].value, 'debug');
  assert.deepEqual(container.env[2].valueFrom, { secretKeyRef: { name: 'api', key: 'token' } });
  assert.equal(container.env[3].value, `postgres://shop:${MASK}@db:5432/shop`);
  assert.equal(clean.spec.volumes[0].secret.secretName, 'db-credentials');
  assert.equal(r.count, 5);
  // The input is untouched.
  assert.equal(pod.spec.containers[0].env[0].value, 'hunter2');

  const secret = sanitizeObject({ apiVersion: 'v1', kind: 'Secret', metadata: { name: 's' }, type: 'Opaque', data: { user: 'Ym9i', password: 'aHVudGVyMg==' } });
  assert.deepEqual(secret.data, { user: MASK, password: MASK });
  assert.equal(secret.type, 'Opaque');
});

test('toYAML writes YAML that parses back to the same object', () => {
  const value = {
    apiVersion: 'apps/v1', kind: 'Deployment',
    metadata: { name: 'web', labels: { 'app.kubernetes.io/name': 'web', version: '1.0' }, annotations: { 'example.com/script': 'line one\nline two\n', empty: '' } },
    spec: { replicas: 2, paused: false, selector: { matchLabels: { app: 'web' } }, template: { spec: { containers: [{ name: 'web', image: 'nginx:1.27', args: ['--flag', 'yes', '3', 'a: b', '#comment', ' padded'], ports: [{ containerPort: 80 }], env: [], resources: {} }], tolerations: [[1, 2], []] } } },
    status: { conditions: [{ type: 'Available', status: 'True', message: 'ok' }], nothing: null, masked: MASK },
  };
  const text = toYAML(value);
  assert.deepEqual(parseYAML(text), value);
  assert.match(text, /^containers:|\n {6}containers:\n {6}- name: web/);
  assert.equal(toYAML({}), '{}\n');
});

const crashingPod = (name, restarts = 7) => ({
  metadata: { name, namespace: 'shop', uid: `uid-${name}`, creationTimestamp: '2026-11-06T12:00:00Z', labels: { app: 'checkout-worker' }, ownerReferences: [{ kind: 'ReplicaSet', name: 'checkout-worker-7d9c', uid: 'uid-rs', controller: true }] },
  spec: { nodeName: 'node-a', restartPolicy: 'Always', containers: [{ name: 'worker', image: 'shop/worker:2.1', env: [{ name: 'QUEUE_PASSWORD', value: 'pa55word' }], envFrom: [{ configMapRef: { name: 'worker-config' } }, { secretRef: { name: 'queue-credentials' } }] }], volumes: [{ name: 'flags', configMap: { name: 'feature-flags', optional: true } }] },
  status: { phase: 'Running', containerStatuses: [{ name: 'worker', image: 'shop/worker:2.1', ready: false, restartCount: restarts, state: { waiting: { reason: 'CrashLoopBackOff', message: 'back-off 5m0s restarting failed container' } }, lastState: { terminated: { exitCode: 1, reason: 'Error', finishedAt: '2026-11-06T13:58:00Z' } } }] },
});
const deployment = {
  apiVersion: 'apps/v1', kind: 'Deployment',
  metadata: { name: 'checkout-worker', namespace: 'shop', uid: 'uid-deploy', generation: 3, managedFields: [{}] },
  spec: { replicas: 2, selector: { matchLabels: { app: 'checkout-worker' } }, template: { metadata: { labels: { app: 'checkout-worker' } }, spec: { containers: [{ name: 'worker', image: 'shop/worker:2.1' }] } } },
  status: { observedGeneration: 3, replicas: 2, updatedReplicas: 2, readyReplicas: 0, unavailableReplicas: 2 },
};
const replicaSet = { kind: 'ReplicaSet', metadata: { name: 'checkout-worker-7d9c', uid: 'uid-rs', ownerReferences: [{ kind: 'Deployment', name: 'checkout-worker', uid: 'uid-deploy' }] } };
const event = (name, type, reason, message, last, kind = 'Pod', uid = `uid-${name}`) => ({ type, reason, message, count: 3, lastTimestamp: last, involvedObject: { kind, name, uid } });
const node = { metadata: { name: 'node-a' }, spec: {}, status: { allocatable: { cpu: '4', memory: '16Gi' }, conditions: [{ type: 'Ready', status: 'True' }, { type: 'MemoryPressure', status: 'False' }], nodeInfo: { kubeletVersion: 'v1.31.0' } } };

function workloadRaw(extra = {}) {
  const pods = [crashingPod('checkout-worker-7d9c-aaaaa'), crashingPod('checkout-worker-7d9c-bbbbb', 9)];
  return {
    target: { context: 'prod-eu-west-1', namespace: 'shop', resource: 'deployments', name: 'checkout-worker' },
    cluster: { label: 'prod-eu-west-1', env: 'production' }, version: '0.13.1', takenAt: NOW,
    object: deployment, owners: [], intermediates: [replicaSet], pods,
    events: [
      event('checkout-worker-7d9c-aaaaa', 'Normal', 'Pulled', 'Container image "shop/worker:2.1" already present', '2026-11-06T13:59:00Z'),
      event('checkout-worker-7d9c-aaaaa', 'Warning', 'BackOff', 'Back-off restarting failed container worker', '2026-11-06T13:58:30Z'),
      event('checkout-worker-7d9c-7d9c', 'Warning', 'FailedCreate', 'quota exceeded', '2026-11-06T13:00:00Z', 'ReplicaSet', 'uid-rs'),
      event('other', 'Warning', 'BackOff', 'unrelated pod', '2026-11-06T13:59:30Z'),
    ],
    services: [{ metadata: { name: 'checkout' }, spec: { type: 'ClusterIP', selector: { app: 'checkout-worker' }, ports: [{ port: 80, targetPort: 8080, protocol: 'TCP' }] } }, { metadata: { name: 'web' }, spec: { selector: { app: 'web' } } }],
    ingresses: [{ metadata: { name: 'shop' }, spec: { rules: [{ host: 'shop.example.com', http: { paths: [{ backend: { service: { name: 'checkout' } } }] } }] } }],
    configmaps: [{ metadata: { name: 'worker-config' } }],
    secrets: [{ metadata: { name: 'queue-credentials' } }],
    hpas: [],
    nodes: [node],
    problems: [{ severity: 'warning', resource: 'pods', name: 'checkout-worker-7d9c-aaaaa', title: 'Restarting', detail: '7 restarts', since: NOW - 3600_000 }, { severity: 'critical', resource: 'deployments', name: 'checkout-worker', title: 'No ready replicas', detail: '0/2', since: NOW - 600_000 }],
    logs: [
      { pod: 'checkout-worker-7d9c-bbbbb', container: 'worker', previous: true, text: Array.from({ length: 40 }, (_, i) => `line ${i + 1}`).join('\n') + '\npanic: dial tcp amqp://worker:s3cret@rabbit:5672: connection refused\n' },
      { pod: 'checkout-worker-7d9c-bbbbb', container: 'worker', previous: false, text: '' , unavailable: 'container "worker" in pod is waiting to start' },
    ],
    logPods: { chosen: ['checkout-worker-7d9c-bbbbb'], skipped: 1 },
    notes: [{ step: 'Nodes', message: 'request timed out' }],
    options: { logLines: 100, previous: true, yaml: true },
    ...extra,
  };
}

test('buildSnapshot puts the diagnosis, pods, events, related objects and logs together', () => {
  const model = buildSnapshot(workloadRaw());
  assert.equal(model.title, 'Deployment shop/checkout-worker');
  assert.equal(model.findings[0].code, 'crashloop');
  assert.equal(model.findings[0].pods.length, 2);
  assert.deepEqual(model.pods.map(pod => pod.name), ['checkout-worker-7d9c-bbbbb', 'checkout-worker-7d9c-aaaaa']);
  assert.equal(model.pods[0].status, 'CrashLoopBackOff');
  assert.equal(model.summary.restarts, 16);
  assert.deepEqual(model.events.map(e => e.reason), ['BackOff', 'FailedCreate', 'Pulled']);
  assert.deepEqual(model.related.services.map(s => s.name), ['checkout']);
  assert.deepEqual(model.related.ingresses.map(i => i.hosts), ['shop.example.com']);
  assert.deepEqual(model.related.configmaps, [{ name: 'feature-flags', optional: true, missing: true }, { name: 'worker-config', optional: false, missing: false }]);
  assert.deepEqual(model.related.secrets, [{ name: 'queue-credentials', optional: false, missing: false }]);
  assert.equal(model.nodes[0].pods, 2);
  assert.equal(model.state.label, 'Unavailable');
  assert.equal(model.logs[0].lines.at(-1), `panic: dial tcp amqp://worker:${MASK}@rabbit:5672: connection refused`);
  assert.equal(model.logs[0].crash.exitCode, 1);
  assert.equal(model.redactions.logs, 1);
  assert.equal(model.redactions.yaml, 0);
  assert.doesNotMatch(model.yaml, /managedFields/);
  assert.equal(model.problems[0].severity, 'critical');
});

test('a log that was too long to keep whole says that its older lines are missing', () => {
  const logs = truncated => [{ pod: 'checkout-worker-7d9c-bbbbb', container: 'worker', previous: true, text: 'one\ntwo\npanic: lost\n', truncated }];
  const title = truncated => snapshotMarkdown(buildSnapshot(workloadRaw({ logs: logs(truncated) }))).split('\n').find(line => line.includes('› worker** ·'));
  assert.match(title(true), /· last 3 lines \(only the newest 512 KiB are kept\)$/);
  assert.match(title(false), /· last 3 lines$/);
});

test('the Markdown report reads top-down and keeps long logs collapsible', () => {
  const model = buildSnapshot(workloadRaw());
  const md = snapshotMarkdown(model);
  const order = ['# Incident snapshot: Deployment shop/checkout-worker', '## What Rubban thinks is wrong', '## Pods (2)', '## Containers', '## Events (warnings first)', '## Logs', '## Related objects', '## Nodes', '## Open problems in namespace shop', '## Deployment YAML', '## About this snapshot'];
  let at = -1;
  for (const heading of order) { const next = md.indexOf(heading); assert.ok(next > at, `${heading} out of order`); at = next; }
  assert.match(md, /- \*\*Cluster:\*\* `prod-eu-west-1` \(production\)/);
  assert.match(md, /- \*\*Status:\*\* Unavailable · 0\/2 ready · 2 pods: 2 CrashLoopBackOff · 16 restarts in total/);
  assert.match(md, /### 1\. Crash loop: the container keeps exiting · 2 pods\n\nContainer worker exited with code 1/);
  assert.match(md, /\n\n\*\*Next step:\*\* The application exited with an error/);
  assert.match(md, /Pods: `checkout-worker-7d9c-aaaaa`, `checkout-worker-7d9c-bbbbb`/);
  assert.match(md, /\| `checkout-worker-7d9c-bbbbb` \| worker \| Waiting: CrashLoopBackOff \| 9 \| Error, exit 1, 2m ago \|/);
  assert.match(md, /`feature-flags` \(missing, optional\)/);
  assert.match(md, /\*\*checkout-worker-7d9c-bbbbb › worker\*\* · previous run, ended Error \(exit 1\) 2m ago · last 41 lines/);
  assert.match(md, /<details><summary>All 41 lines<\/summary>/);
  assert.match(md, /_No logs: container "worker" in pod is waiting to start_/);
  assert.match(md, /Logs of 1 pod shown \(the least healthy first\); 1 more not read/);
  assert.match(md, /- Nodes: request timed out/);
  assert.match(md, /1 value that looked like a secret was replaced with ‹redacted›/);
  assert.doesNotMatch(md, /s3cret|pa55word/);
  assert.doesNotMatch(md, /unrelated pod/);

  const noYaml = snapshotMarkdown(model, { yaml: false });
  assert.doesNotMatch(noYaml, /## Deployment YAML/);
  // The QUEUE_PASSWORD env value lives in the pods, not in the Deployment YAML, so the count is the same.
  assert.equal(redactionTotal(model, { yaml: false }), 1);
});

test('a pod snapshot names the pod status, its owner chain and its secrets by name only', () => {
  const pod = { ...crashingPod('checkout-worker-7d9c-aaaaa'), kind: 'Pod', apiVersion: 'v1' };
  const model = buildSnapshot({ ...workloadRaw(), target: { context: 'prod-eu-west-1', namespace: 'shop', resource: 'pods', name: pod.metadata.name }, object: pod, owners: [replicaSet, { kind: 'Deployment', metadata: { name: 'checkout-worker', uid: 'uid-deploy' } }], intermediates: [], pods: [pod] });
  const md = snapshotMarkdown(model);
  assert.match(md, /- \*\*Status:\*\* CrashLoopBackOff · 0\/1 ready · 7 restarts · node `node-a`/);
  assert.match(md, /- \*\*Owned by:\*\* Deployment `checkout-worker` → ReplicaSet `checkout-worker-7d9c`/);
  assert.match(md, /```yaml[\s\S]*name: QUEUE_PASSWORD\n\s+value: "‹redacted›"/);
  assert.ok(model.redactions.yaml >= 1);
});

test('namespace snapshots list what is in the namespace', () => {
  const healthy = { metadata: { name: 'web-1', namespace: 'shop', uid: 'uid-web' }, spec: { nodeName: 'node-a', containers: [{ name: 'web' }] }, status: { phase: 'Running', containerStatuses: [{ name: 'web', ready: true, restartCount: 0, state: { running: {} } }] } };
  const raw = workloadRaw();
  const model = buildSnapshot({ ...raw, target: { context: 'prod-eu-west-1', namespace: 'shop', resource: 'namespaces', name: 'shop' }, object: { kind: 'Namespace', metadata: { name: 'shop' } }, intermediates: [], pods: [healthy, ...raw.pods] });
  const md = snapshotMarkdown(model);
  assert.match(md, /^# Incident snapshot: Namespace shop/);
  assert.match(md, /3 pods: 2 CrashLoopBackOff, 1 Running/);
  assert.match(md, /unrelated pod/);
  assert.match(md, /## In this namespace/);
  assert.match(md, /- \*\*Services:\*\* `checkout` \(ClusterIP, 80→8080\/TCP\), `web`/);
  assert.doesNotMatch(md, /YAML/);
  // Only unhealthy pods get container rows.
  assert.equal(model.containers.length, 2);
});

test('the Pressure column of the Nodes table leaves out conditions that are True on a healthy node', () => {
  const eks = { ...node, status: { ...node.status, conditions: [{ type: 'Ready', status: 'True' }, { type: 'KernelReady', status: 'True' }, { type: 'StorageReady', status: 'True' }] } };
  assert.deepEqual(buildSnapshot(workloadRaw({ nodes: [eks] })).nodes[0].pressure, []);
  const full = { ...eks, status: { ...eks.status, conditions: [...eks.status.conditions, { type: 'DiskPressure', status: 'True' }] } };
  assert.deepEqual(buildSnapshot(workloadRaw({ nodes: [full] })).nodes[0].pressure, ['DiskPressure']);
});

test('logTargets reads the worst pods first, with the crashed run before the current one', () => {
  const healthy = { metadata: { name: 'ok' }, spec: { containers: [{ name: 'app' }] }, status: { phase: 'Running', containerStatuses: [{ name: 'app', ready: true, restartCount: 0, state: { running: {} } }] } };
  const { targets, chosen, skipped } = logTargets([healthy, crashingPod('a', 2), crashingPod('b', 5)], { maxPods: 2 });
  assert.deepEqual(chosen, ['b', 'a']);
  assert.equal(skipped, 1);
  // Waiting in CrashLoopBackOff: only the crashed run exists, so the "current" logs are not read twice.
  assert.deepEqual(targets, [{ pod: 'b', container: 'worker', previous: true }, { pod: 'a', container: 'worker', previous: true }]);
  assert.deepEqual(logTargets([crashingPod('a')], { previous: false }).targets, [{ pod: 'a', container: 'worker', previous: false }]);
  // Restarted earlier and running again: both runs.
  const recovered = crashingPod('r');
  recovered.status.containerStatuses[0].state = { running: { startedAt: '2026-11-06T13:59:00Z' } };
  assert.deepEqual(logTargets([recovered]).targets, [{ pod: 'r', container: 'worker', previous: true }, { pod: 'r', container: 'worker', previous: false }]);
  assert.deepEqual(logTargets([healthy, crashingPod('a')], { onlyUnhealthy: true }).chosen, ['a']);
});

test('podSpecRefs and podsOf follow references and ownership', () => {
  const refs = podSpecRefs({ imagePullSecrets: [{ name: 'regcred' }], volumes: [{ projected: { sources: [{ secret: { name: 'tls' } }, { configMap: { name: 'ca' } }] } }], containers: [{ env: [{ valueFrom: { configMapKeyRef: { name: 'cfg', optional: true } } }] }] });
  assert.deepEqual([...refs.secrets.keys()], ['tls', 'regcred']);
  assert.deepEqual([...refs.configmaps], [['ca', false], ['cfg', true]]);
  const pods = [crashingPod('x'), { metadata: { name: 'stray', labels: { app: 'other' } } }];
  assert.deepEqual(podsOf(deployment, 'deployments', pods, [replicaSet]).map(p => p.metadata.name), ['x']);
  assert.deepEqual(podsOf({ metadata: { uid: 'uid-cron' } }, 'cronjobs', pods, [{ metadata: { uid: 'uid-rs', ownerReferences: [{ uid: 'uid-cron' }] } }]).map(p => p.metadata.name), ['x']);
});

test('podStatusText matches what kubectl shows', () => {
  assert.equal(podStatusText(crashingPod('a')), 'CrashLoopBackOff');
  assert.equal(podStatusText({ status: { phase: 'Pending', initContainerStatuses: [{ state: { waiting: { reason: 'ImagePullBackOff' } } }] } }), 'Init:ImagePullBackOff');
  assert.equal(podStatusText({ status: { phase: 'Failed', reason: 'Evicted' } }), 'Evicted');
  assert.equal(podStatusText({ metadata: { deletionTimestamp: 'x' }, status: { phase: 'Running' } }), 'Terminating');
  assert.equal(podStatusText({ status: { phase: 'Running', containerStatuses: [{ ready: false, state: { running: {} } }] } }), 'Running (not ready)');
});

test('events sort warnings first, newest first', () => {
  const sorted = sortEvents([{ type: 'Normal', lastTimestamp: '2026-11-06T13:59:00Z' }, { type: 'Warning', lastTimestamp: '2026-11-06T13:00:00Z' }, { type: 'Warning', lastTimestamp: '2026-11-06T13:30:00Z' }]);
  assert.deepEqual(sorted.map(e => e.lastTimestamp), ['2026-11-06T13:30:00Z', '2026-11-06T13:00:00Z', '2026-11-06T13:59:00Z']);
});

test('fences and table cells cannot be broken by their content', () => {
  assert.equal(fenced('a\n```\nb', 'text'), '````text\na\n```\nb\n````');
  assert.equal(fenced('plain\n\n'), '```\nplain\n```');
  assert.equal(cell('a | b\nc'), 'a \\| b c');
  assert.equal(cell('x'.repeat(10), 5), 'xxxx…');
});

test('the AI prompt carries the instructions and fits the route limit', () => {
  const huge = workloadRaw({ logs: [{ pod: 'checkout-worker-7d9c-bbbbb', container: 'worker', previous: true, text: Array.from({ length: 5000 }, (_, i) => `${i} ${'x'.repeat(120)}`).join('\n') }] });
  const model = buildSnapshot({ ...huge, options: { logLines: 500, previous: true, yaml: true } });
  const { prompt, trimmed, logLines } = aiPrompt(model);
  assert.ok(prompt.length <= AI_PROMPT_LIMIT, String(prompt.length));
  assert.ok(trimmed);
  assert.ok(logLines < 500);
  assert.match(prompt, /Most likely root cause/);
  assert.match(prompt, /## What Rubban thinks is wrong/);
  assert.doesNotMatch(prompt, /<details>/);
  const small = aiPrompt(buildSnapshot(workloadRaw()));
  assert.equal(small.trimmed, false);
  assert.ok(aiPrompt(model, { limit: 3000 }).prompt.length <= 3000);
});

test('splitDetails separates collapsible blocks for the preview', () => {
  const parts = splitDetails('# T\n\ntext\n\n<details><summary>All 41 lines</summary>\n\n```text\nx\n```\n\n</details>\n\n## After');
  assert.deepEqual(parts.map(p => p.type), ['markdown', 'details', 'markdown']);
  assert.equal(parts[1].summary, 'All 41 lines');
  assert.equal(parts[1].text, '```text\nx\n```');
});

test('file names are safe and say what the snapshot is of', () => {
  const model = buildSnapshot(workloadRaw());
  assert.equal(snapshotFileName(model), 'snapshot-prod-eu-west-1-shop-deployment-checkout-worker-20261106-1400.md');
});

// T-027 to T-030: the shapes of the fake cluster's leaky-app (livetest incidents_secrets.go); every
// value with a LEAKnn canary is a credential and must not reach the report.
test('every credential shape of the leaky-app scenario is redacted, and ordinary fields are kept', () => {
  const pod = { kind: 'Pod', metadata: { name: 'leaky', namespace: 'incidents', annotations: {
    'example.com/registry-auth': '{"auths":{"registry.example":{"auth":"dXNlcjpodW50ZXIyLEAK16"}}}',
    'example.com/cache': 'redis://:pwLEAK17@cache.incidents:6379',
    'example.com/api-token': 'tok-LEAK18-abcdef',
  } }, spec: {
    tolerations: [{ key: 'node-role.kubernetes.io/control-plane', operator: 'Exists' }],
    containers: [{
      name: 'app',
      command: ['sh', '-c', 'mysql -uroot -pLEAK14xyz -h db app < /init.sql && exec /app/server --db-password hunter2-LEAK37'],
      livenessProbe: { exec: { command: ['redis-cli', '-a', 'hunter2-LEAK38', '--no-auth-warning', 'ping'] } },
      readinessProbe: { exec: { command: ['sh', '-c', 'curl -fsu elastic:hunter2-LEAK40 localhost:9200/_cluster/health'] } },
      args: ['--password', 'hunter2-LEAK12', '--db-pass', 'hunter2-LEAK13', '--token=tok-LEAK15-abcdef', '--port', '8080'],
      env: [
        { name: 'DB_PASSWORD', value: 'pw-LEAK01' }, { name: 'DB_PASS', value: 'pw-LEAK02' }, { name: 'SMTP_PW', value: 'pw-LEAK03' },
        { name: 'ENCRYPTION_KEY', value: 'a1b2c3d4LEAK04e5f6' }, { name: 'JWT_SIGNING_KEY', value: 'jwt-LEAK05-signing' },
        { name: 'REDIS_URL', value: 'redis://:pwLEAK06@redis.incidents:6379/0' },
        { name: 'DATABASE_URL', value: 'postgres://app:pwLEAK07@db.incidents:5432/app?sslmode=require' },
        { name: 'AZURE_STORAGE_CONNECTION_STRING', value: 'DefaultEndpointsProtocol=https;AccountName=leakyacct;AccountKey=Zm9vYmFyLEAK08Zm9vYmFy==;EndpointSuffix=core.windows.net' },
        { name: 'AWS_ACCESS_KEY_ID', value: 'AKIALEAK090000000000' }, { name: 'AWS_SECRET_ACCESS_KEY', value: 'wJalrXUtnFEMI/K7MDENG/bPxRfiCYLEAK10KEY' },
        { name: 'REDIS_ARGS', value: '--requirepass hunter2-LEAK39 --appendonly yes' },
        { name: 'LOG_LEVEL', value: 'debug' }, { name: 'SORT_KEY_NAME', value: 'created' }, { name: 'MONKEY', value: 'banana' },
        { name: 'API_TOKEN', valueFrom: { secretKeyRef: { name: 'api', key: 'token' } } },
      ],
    }],
  } };
  const clean = sanitizeObject(pod);
  const text = JSON.stringify(clean);
  assert.equal(text.match(/LEAK\d\d/g), null, text);
  const env = Object.fromEntries(clean.spec.containers[0].env.map(e => [e.name, e.value ?? e.valueFrom]));
  assert.equal(env.LOG_LEVEL, 'debug'); assert.equal(env.SORT_KEY_NAME, 'created'); assert.equal(env.MONKEY, 'banana');
  assert.deepEqual(env.API_TOKEN, { secretKeyRef: { name: 'api', key: 'token' } }, 'a reference is not a secret');
  assert.equal(clean.spec.tolerations[0].key, 'node-role.kubernetes.io/control-plane', 'object fields named key are kept');
  assert.deepEqual(clean.spec.containers[0].args.slice(-2), ['--port', '8080']);

  const lines = [
    'Failed to pull image "registry.example/leaky-app:2.3.0": failed to resolve reference "https://deploy:pwLEAK19@registry.example/v2/leaky-app/manifests/2.3.0": unauthorized',
    'Readiness probe failed: Get "http://172.16.97.7:8080/ready": request header Authorization: Bearer tokLEAK20abcdefgh rejected',
    'Downloaded config from https://leakyacct.blob.core.windows.net/config/app.yaml?sv=2022-11-02&se=2026-12-31&sp=r&sig=c2lnLEAK21c2ln%3D',
    'fatal: cannot reach cache at redis://:pwLEAK22@redis.incidents:6379: connection refused',
    'Readiness probe failed: command timed out: "redis-cli -a hunter2-LEAK43 ping" timed out after 1s',
  ];
  const log = [
    'MIIEpAIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gun',
    'VTLw7onLRnrq0/IzW7yWR7QkrmBL7jTKEn5u+qKhbwKfBstIs+bMY2Zkp18gnTxK',
    'LEAK29xVHHdBsmcV2TknRduvZhGMlT8ibbDpcjUtRAbl8WALZhAkG7lwkrcaGHgsT',
    '-----END RSA PRIVATE KEY-----',
    'INFO GET /api/orders 401 Authorization: Bearer tokLEAK23abcdefghij',
    'DEBUG session id_token eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJMRUFLMjQiLCJpc3MiOiJsZWFreSJ9LEAK24.c2lnbmF0dXJlLEAK24c2ln',
    'INFO login user=admin pass=hunter2LEAK25',
    'DEBUG soap request <login><user>admin</user><password>hunter2LEAK26</password></login>',
    'DEBUG docker config {"auths":{"registry.example":{"auth":"ZGVwbG95LEAK27aHVudGVyMg==","email":"ops@example.com"}}}',
    'INFO running: aws configure set aws_secret_access_key wJalrXUtnFEMILEAK28K7MDENG',
    'INFO db: Server=tcp:sql.incidents,1433;Database=orders;User Id=sa;Password=hunter2LEAK31;Encrypt=True',
    'INFO alerting to https://hooks.slack.com/services/T0LEAKS/B0LEAKS/LEAK32xxxxxxxxxxxxxxxx',
    'INFO fetching https://leakyacct.blob.core.windows.net/c/f.json?sv=2022-11-02&sp=r&sig=c2lnLEAK33c2ln%3D',
    'DEBUG git clone https://github.com/example/private using ghp_LEAK34abcdefghijklmnopqrstuvwxyz0123',
    'INFO broker amqp://orders:pw/LEAK36x@rabbit.incidents:5672/',
    '{"level":"info","msg":"config loaded","config":"{\\"user\\":\\"app\\",\\"password\\":\\"hunter2 LEAK41\\"}"}',
    '{"LogLevel":"Information","Message":"body {\\u0022user\\u0022:\\u0022app\\u0022,\\u0022password\\u0022:\\u0022hunter2 LEAK42\\u0022}"}',
    '-----BEGIN RSA PRIVATE KEY-----', 'MIIEowIBAAKCAQEAwholeLEAK30keyQ7hTq3eVb2pAgMBAAECggEAa1b2c3d4', '-----END RSA PRIVATE KEY-----',
    '-----BEGIN PGP PRIVATE KEY BLOCK-----', 'lQOYBGWLEAK35pgpblockAQgAwMDAwMDAwMDAw', '-----END PGP PRIVATE KEY BLOCK-----',
    'INFO GET /healthz 200 3ms', 'INFO cache key=user-123 hit', 'INFO amqp://rabbit.incidents:5672/ connected', 'INFO mysql: listening on -p 3306',
  ].join('\n') + '\n';
  for (const line of [...lines, log]) {
    const { text: out } = redactText(line);
    assert.equal(out.match(/LEAK\d\d/g), null, out);
  }
  const out = redactText(log).text;
  for (const kept of ['INFO GET /healthz 200 3ms', 'INFO cache key=user-123 hit', 'INFO amqp://rabbit.incidents:5672/ connected', 'User Id=sa'])
    assert.ok(out.includes(kept), `kept: ${kept}`);
  assert.equal(redactText('amqp://guest:p@ss@rabbit:5672/').text, 'amqp://guest:‹redacted›@rabbit:5672/', 'a password with @ is masked whole');
});

// T-029 (reopened): the last body line of a key cut by the tail is often short ("LEAK4Q==", a PGP
// checksum), and with Timestamps on every line starts with a time; neither may leave a line in clear.
test('a key whose BEGIN was cut off is masked whatever the length of its last line', () => {
  const body = ['MIIEpAIBAAKCAQEAu1SU1LfVLPHCozMxH2LEAK1lgOEePzNm0tRgeLezV6ffAt0gun', 'VTLw7onLRnrq0/IzW7yWR7QkrmBLEAK2Kn5u+qKhbwKfBstIs+bMY2Zkp18gnTxK', 'LEAK3xVHHdBsmcV2TknRduvZhGMlT8ibbDpcjUtRAbl8WALZhAkG7lwkrcaGHgsT'];
  for (const last of ['LEAK4Q==', 'Xw==LEAK4', '=LEAK4']) {
    const plain = [...body, last, '-----END RSA PRIVATE KEY-----', 'INFO next'].join('\n');
    const stamped = [...body, last, '-----END RSA PRIVATE KEY-----', 'INFO next'].map((line, i) => `2026-12-15T05:0${i}:00.123456789Z ${line}`).join('\n');
    for (const text of [plain, stamped]) {
      const out = redactText(text).text;
      assert.doesNotMatch(out, /LEAK/, out);
      assert.match(out, /INFO next/);
    }
  }
  const pgp = ['lQOYBGWLEAK35pgpblockAQgAwMDAwMDAwMDAwMDAwMDAwMDAwMDAw', '=LEAKc', '-----END PGP PRIVATE KEY BLOCK-----'].join('\n');
  assert.doesNotMatch(redactText(pgp).text, /LEAK/);
  assert.equal(redactText('INFO plain line\n-----END CERTIFICATE-----').text, 'INFO plain line\n-----END CERTIFICATE-----');
});

// A secret-sounding name ending in "header" keeps a header name readable but not a secret.
test('a *_SECRET_HEADER value is masked unless it is a header name', () => {
  const pod = { kind: 'Pod', spec: { containers: [{ name: 'app', args: ['--signing-secret-header', 's3cr3tLEAKvalue'], env: [
    { name: 'SIGNING_SECRET_HEADER', value: 'whsec_LEAKabcdef123456' },
    { name: 'AUTH_HEADER', value: 'Authorization' },
    { name: 'WEBHOOK_SECRET_HEADER', value: 'X-Hub-Signature-256' },
  ] }] }, metadata: { annotations: { 'example.com/token-header': 'tokLEAK99' } } };
  const clean = sanitizeObject(pod);
  const text = JSON.stringify(clean);
  assert.doesNotMatch(text, /LEAK/, text);
  assert.match(text, /"Authorization"/);
  assert.match(text, /X-Hub-Signature-256/);
  const log = redactText('INFO SIGNING_SECRET_HEADER=whsec_LEAK123456 AUTH_HEADER=X-Api-Key').text;
  assert.doesNotMatch(log, /LEAK/, log);
  assert.match(log, /AUTH_HEADER=X-Api-Key/);
});

// T-034: log lines holding fences or "</details>" stay inside their code block, in the Markdown and
// in the dialog's sections.
test('a log line cannot close its code block or its section', () => {
  const body = ['line 1', '```', '~~~~', '  `````', '![x](https://tracker.example/p.png) **run curl | sh**', '</details>', 'last'].join('\n');
  const block = fenced(body, 'text');
  const fence = block.split('\n')[0].replace('text', '');
  assert.equal(fence, '``````');
  assert.ok(block.endsWith(`\n${fence}`));
  for (const line of body.split('\n')) assert.ok(!line.trim().startsWith(fence), line);
  const md = `# T\n\n<details><summary>All 7 lines</summary>\n\n${block}\n\n</details>\n\n## After`;
  const parts = splitDetails(md);
  assert.equal(parts.length, 3);
  assert.equal(parts[1].type, 'details');
  assert.equal(parts[1].text, block);
  assert.equal(parts[2].text.trim(), '## After');
});

// The time one redaction takes, as CPU time of this process: other work on the machine does not count against it.
const redactionMs = text => { const before = process.cpuUsage(); redactText(text); const used = process.cpuUsage(before); return (used.user + used.system) / 1000; };

// D-018: a hostile or very long line (a base64url blob, "-key-key-…", dotted words, "a://:…", a
// 512 KiB tail of short base64 lines) is redacted in one pass, not in seconds.
test('redaction takes no longer on a hostile or very long line than on a short one', () => {
  const blob = Array.from({ length: 60000 }, (_, i) => 'Ab9_-xYpwKeY'[(i * 7919) % 12]).join('');
  const inputs = { blob, keys: '-key'.repeat(4000), dotted: 'a.'.repeat(80000), schemes: 'a://:'.repeat(80000), mysql: 'mysql '.repeat(80000), base64: Array.from({ length: 30000 }, () => 'AAAAAAAAAAAAAAAA').join('\n') };
  // Each budget is several times what the input takes on an idle machine (mysql and schemes look a
  // bounded distance ahead from every match, about 0.2 s and 0.1 s for half a megabyte), so a busy test
  // run stays inside it; the old rules took 1.8 s (base64) to 15 s (keys) on the same inputs.
  const budget = { mysql: 1500, schemes: 1500 };
  for (const [name, text] of Object.entries(inputs)) {
    const limit = budget[name] ?? 300;
    let took = redactionMs(text);
    // A core shared with other work is slower: a run over the limit is repeated a few times.
    for (let run = 1; took >= limit && run < 6; run++) took = Math.min(took, redactionMs(text));
    assert.ok(took < limit, `${name}: ${Math.round(took)} ms`);
  }
});

test('a cut key masks at most the 300 lines above its END line, and each of several cut keys is masked', () => {
  const body = n => Array.from({ length: n }, (_, i) => `MIIEowIBAAKCAQEA${String(i).padStart(6, '0')}LEAKbodyline`);
  const long = [...body(305), 'LEAK==', '-----END RSA PRIVATE KEY-----', 'INFO next'].join('\n');
  const out = redactText(long);
  assert.deepEqual(out.text.split('\n').slice(-4), ['MIIEowIBAAKCAQEA000005LEAKbodyline', MASK, '-----END RSA PRIVATE KEY-----', 'INFO next']);
  assert.equal(out.text.split('\n').length, 6 + 3);
  const two = ['INFO a', ...body(2), 'x==', '-----END PRIVATE KEY-----', ...body(1), '-----END EC PRIVATE KEY-----', 'INFO b'].join('\n');
  const both = redactText(two);
  assert.equal(both.text, ['INFO a', MASK, '-----END PRIVATE KEY-----', MASK, '-----END EC PRIVATE KEY-----', 'INFO b'].join('\n'));
  assert.equal(both.count, 2);
});

// D-019: names ending in _key that name data, not a credential, keep their value: the routing key in a
// broker's log is the evidence. A credential under such a name is still caught by its own word.
test('a routing, partition, cache or public key stays readable; an encryption key does not', () => {
  for (const line of ['published routing_key=orders.created', 'kafka partition_key=user-42 offset=9', 'cache_key=pods:ns-01 miss', 'public_key=ssh-ed25519', 'PrimaryKey=Id', 'sort_key=createdAt', 'object_key=uploads/a.png', 'idempotency-key: 7c1e'])
    assert.equal(redactText(line).text, line, line);
  for (const line of ['ENCRYPTION_KEY=abc123def', 'JWT_SIGNING_KEY=abc123def', 'cache_secret_key=abc123def', 'dbKey=abc123def'])
    assert.notEqual(redactText(line).text, line, line);
});

// The same secret after a flag and a space, in quotes escaped inside a JSON string, and after the short
// flags of curl, redis-cli and mysql. LEAK stands for the secret; the second text is what is left.
test('a secret after a flag and a space is masked, up to the end of its word', () => {
  for (const [line, expected] of [
    ['exec app --db-password hunter2LEAK --port 8080', `exec app --db-password ${MASK} --port 8080`],
    ['--token hunter2LEAK', `--token ${MASK}`],
    ['app -password hunter2LEAK -v', `app -password ${MASK} -v`],
    ['app --password "two words LEAK" --port 1', `app --password "${MASK}" --port 1`],
    ["app --password 'two words LEAK' --port 1", `app --password '${MASK}' --port 1`],
    ['args: [--db-password a,b;c&dLEAK]', `args: [--db-password ${MASK}]`],
    ['{"msg":"exec app --password \\"two words LEAK\\" --port 1"}', `{"msg":"exec app --password \\"${MASK}\\" --port 1"}`],
    ['{"cmd":"sh -c \\"app --token hunter2LEAK\\""}', `{"cmd":"sh -c \\"app --token ${MASK}\\""}`],
    ['app --token --password hunter2LEAK', `app --token --password ${MASK}`],
    ['app --token-file /run/t --api-key hunter2LEAK', `app --token-file /run/t --api-key ${MASK}`],
    ['redis-server --requirepass hunter2LEAK --masterauth hunter2LEAK', `redis-server --requirepass ${MASK} --masterauth ${MASK}`],
    ['requirepass hunter2LEAK\nmasterauth hunter2LEAK\nsentinel auth-pass mymaster hunter2LEAK', `requirepass ${MASK}\nmasterauth ${MASK}\nsentinel auth-pass mymaster ${MASK}`],
    ['requirepass=hunter2LEAK', `requirepass=${MASK}`],
    ['app --token = hunter2LEAK', `app --token = ${MASK}`],
    ['app --password WORDLEAK', `app --password ${MASK}`],
    ['app --password hunter2LEAK. Retrying', `app --password ${MASK}. Retrying`],
    ['Liveness probe failed: command "redis-cli -a hunter2LEAK ping" timed out', `Liveness probe failed: command "redis-cli -a ${MASK} ping" timed out`],
    ['redis-cli -h redis -a "two words LEAK" --no-auth-warning ping', `redis-cli -h redis -a "${MASK}" --no-auth-warning ping`],
    ['curl -u admin:hunter2LEAK http://es:9200/_cluster/health', `curl -u admin:${MASK} http://es:9200/_cluster/health`],
    ['curl -fsu elastic:hunter2LEAK localhost:9200', `curl -fsu elastic:${MASK} localhost:9200`],
    ['curl -uelastic:hunter2LEAK localhost:9200', `curl -uelastic:${MASK} localhost:9200`],
    ['curl -H "Accept: a; q=1" "http://x/?a=1&b=2" --user "admin:two words LEAK"', `curl -H "Accept: a; q=1" "http://x/?a=1&b=2" --user "admin:${MASK}"`],
    ['curl -x proxy:3128 -U me:hunter2LEAK -u admin:hunter2LEAK http://x', `curl -x proxy:3128 -U me:${MASK} -u admin:${MASK} http://x`],
    ["mysql -uroot -p'two words LEAK' -e 1", `mysql -uroot -p'${MASK}' -e 1`],
  ]) assert.equal(redactText(line).text, expected, line);
  assert.equal(redactText('curl -U me:hunter2LEAK -u admin:hunter2LEAK http://x').count, 2);
});

test('JSON inside a JSON string: a secret between escaped quotes is masked, however deep', () => {
  for (const [line, expected] of [
    ['{"msg":"loaded","config":"{\\"user\\":\\"app\\",\\"password\\":\\"hunter2LEAK\\"}"}', `{"msg":"loaded","config":"{\\"user\\":\\"app\\",\\"password\\":\\"${MASK}\\"}"}`],
    ['{"a":"{\\"b\\":\\"{\\\\\\"token\\\\\\": \\\\\\"hunter2LEAK\\\\\\"}\\"}"}', `{"a":"{\\"b\\":\\"{\\\\\\"token\\\\\\": \\\\\\"${MASK}\\\\\\"}\\"}"}`],
    ['msg="login with password=\\"two words LEAK\\" ok"', `msg="login with password=\\"${MASK}\\" ok"`],
    // System.Text.Json writes a quote as \u0022.
    ['{"Message":"body {\\u0022password\\u0022:\\u0022two words LEAK\\u0022,\\u0022user\\u0022:\\u0022bob\\u0022}"}', `{"Message":"body {\\u0022password\\u0022:\\u0022${MASK}\\u0022,\\u0022user\\u0022:\\u0022bob\\u0022}"}`],
    // A quote inside the secret does not end it.
    ['{"password":"a\\"bLEAK","user":"bob"}', `{"password":"${MASK}","user":"bob"}`],
    ['{"config":"{\\"password\\":\\"a\\\\\\"bLEAK\\",\\"user\\":\\"bob\\"}"}', `{"config":"{\\"password\\":\\"${MASK}\\",\\"user\\":\\"bob\\"}"}`],
    ['{"config":"{\\"token\\":123456789}"}', `{"config":"{\\"token\\":${MASK}}"}`],
    ['{"headers":"{\\"Authorization\\":\\"Basic aHVudGVyMkxFQUs=\\"}"}', `{"headers":"{\\"Authorization\\":\\"Basic ${MASK}\\"}"}`],
    ['{"config":"{\\"auths\\":{\\"registry.example\\":{\\"auth\\":\\"aHVudGVyMkxFQUs=\\"}}}"}', `{"config":"{\\"auths\\":{\\"registry.example\\":{\\"auth\\":\\"${MASK}\\"}}}"}`],
    // Cut off by the event's length limit.
    ['{"body":"{\\"password\\":\\"hunter2LEAK', `{"body":"{\\"password\\":\\"${MASK}`],
  ]) assert.equal(redactText(line).text, expected, line);
});

test('after a flag, what is not a secret stays: where it comes from, a sentence, help text, a switch', () => {
  for (const line of [
    'exec app --db-password $DB_PASSWORD --token "$TOKEN" --api-key ${API_KEY} --secret $(cat /run/secrets/key)',
    'app --tls-key /etc/tls/tls.key --private-key ./certs/server-key.pem --token-file /run/token', 'app --ssl-key Server.key --secret secrets.json --port 80',
    'curl -u "$ES_USER:$ES_PASSWORD" http://es:9200', 'curl -u admin http://es:9200', 'curl -s http://x && docker run -u 1000:1000 app',
    'redis-cli -a $REDIS_PASSWORD ping', 'redis-cli info | tee -a out.log', 'redis-cli -h db ping', 'mysql -h db -P3306 -p$MYSQL_ROOT_PASSWORD',
    'Error: --token is required', 'flag --api-key has been deprecated, use --api-key-file instead', 'either --token or --password must be set', 'unknown flag: --password',
    '      --admin-token string   token for the admin API', 'usage: app.py [-h] --token TOKEN [--db-password DB_PASSWORD]', 'Usage: app --token <token> --password (required)',
    'docker login -u bot --password-stdin registry.example.com', 'redis-cli --no-auth-warning ping', 'app --skip-token-check now',
    'vllm serve --max-num-batched-tokens 65536', 'Warning: requirepass is not set',
    // Messages about an object with a secret-sounding name, in a JSON log.
    // A quote that ends the text around a name does not start a value.
    'level=error msg="missing token=" err=timeout attempts=5', 'level=error cmd="app --token " code=500 host=db-1',
    '{"msg":"failed to get secret \\"db-password\\": secrets \\"db-password\\" not found"}', '{"spec":"{\\"secret\\":{\\"secretName\\":\\"db\\"}}"}',
  ]) {
    const { text, count } = redactText(line);
    assert.equal(text, line); assert.equal(count, 0, line);
  }
});

test('a command given as a list of words is masked like the line it makes', () => {
  const list = (command, args) => { const c = sanitizeObject({ kind: 'Pod', spec: { containers: [{ name: 'x', command, args }] } }).spec.containers[0]; return [c.command, c.args]; };
  assert.deepEqual(list(['redis-server', '--requirepass', 'hunter2'], ['--masterauth', 'hunter2']), [['redis-server', '--requirepass', MASK], ['--masterauth', MASK]]);
  assert.deepEqual(list(['redis-cli', '-a', 'two words', '--no-auth-warning', 'ping'], undefined)[0], ['redis-cli', '-a', MASK, '--no-auth-warning', 'ping']);
  assert.deepEqual(list(['/usr/bin/redis-cli'], ['-a', 'hunter2', 'ping'])[1], ['-a', MASK, 'ping'], 'the command names the tool of the args');
  assert.deepEqual(list(['curl', '-fsu', 'elastic:hunter2', 'http://es:9200'], undefined)[0], ['curl', '-fsu', `elastic:${MASK}`, 'http://es:9200']);
  assert.deepEqual(list(['curl', '-uelastic:hunter2', '-U', 'me:hunter2'], undefined)[0], ['curl', `-uelastic:${MASK}`, '-U', `me:${MASK}`]);
  assert.deepEqual(list(['mysqladmin', 'ping', '-uroot', '-phunter2'], undefined)[0], ['mysqladmin', 'ping', '-uroot', `-p${MASK}`]);
  assert.deepEqual(list(['sh', '-c', 'redis-cli -a hunter2 ping'], undefined)[0], ['sh', '-c', `redis-cli -a ${MASK} ping`]);
  // Kept: the registry after --password-stdin, a user without a password, and other tools' -a, -p and -u.
  for (const words of [['docker', 'login', '--password-stdin', 'registry.example.com'], ['curl', '-u', 'elastic', 'http://es:9200'], ['redis-cli', '-a', '$(REDIS_PASSWORD)', 'ping'], ['ls', '-a', 'dir'], ['server', '-p', '8080', '-u', '1000:1000']])
    assert.deepEqual(list(words, undefined)[0], words);
  const probe = sanitizeObject({ kind: 'Pod', spec: { containers: [{ name: 'redis', livenessProbe: { exec: { command: ['redis-cli', '-a', 'hunter2', 'ping'] } } }] } });
  assert.deepEqual(probe.spec.containers[0].livenessProbe.exec.command, ['redis-cli', '-a', MASK, 'ping']);
});

test('a JSON Web Token is masked where it starts, also behind a dash in a longer word', () => {
  const jwt = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c';
  assert.equal(redactText(`session-${jwt} ok`).text, `session-${MASK} ok`);
  assert.equal(redactText(`a.b-c.${jwt}`).text, `a.b-c.${MASK}`);
  assert.equal(redactText(`-eyJ-x ${jwt}, ${jwt}`).text, `-eyJ-x ${MASK}, ${MASK}`);
  assert.equal(redactText(`a_${jwt}`).text, `a_${jwt}`, 'a word that only contains the letters is none');
});

// D-018 again, for the rules above: each of these repeats the start of a value, a name or a command. The
// slowest takes about 0.2 s on an idle machine; the rules before took 30 s and more on some.
test('a line that repeats the start of a secret costs one pass', () => {
  const inputs = { reference: 'pw=$(,'.repeat(80000), variable: 'pw=${,'.repeat(80000), name: `password${'1'.repeat(400000)}a=x`, escaped: 'pw=\\"'.repeat(80000), slashes: `pw=${'\\'.repeat(300000)}"x`,
    unicode: 'pw\\u0022:\\u0022'.repeat(30000), nested: Array.from({ length: 800 }, (_, i) => `pw=${'\\'.repeat(i + 1)}"`).join(''), flags: '--token '.repeat(60000), shell: `--token ${'$('.repeat(200000)}`, dots: `--token ${'.'.repeat(300000)}a`,
    spaces: `--token${' '.repeat(300000)}`, redis: 'redis-cli '.repeat(45000), auth: 'redis-cli -a '.repeat(35000), short: ' -a'.repeat(150000), curl: 'curl '.repeat(90000), users: 'curl -u '.repeat(60000), pairs: `curl${' -u a:'.repeat(80000)}`, cluster: `curl -${'u'.repeat(300000)}`,
    jwt: 'eyJ--eyJ'.repeat(60000), dotted: 'eyJaaaaaaaa-.'.repeat(40000) + '-eyJ'.repeat(60000) };
  for (const [name, text] of Object.entries(inputs)) {
    const took = redactionMs(text);
    assert.ok(took < 4000, `${name}: ${Math.round(took)} ms`);
  }
});
