import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { analyze, podSecurityLevel, scoreOf, gradeOf, objectSummary, pssCounts, filterFindings, groupFindings, patchText, managedBy, toYAML, RULES, RULE_BY_ID, CATEGORIES, SEVERITIES, WEIGHTS, isSystemNamespace, memoryLimitPlan } from './advisor-rules.js';
import { parseMemory } from './format.js';

const require = createRequire(import.meta.url);
const YAML = require('yaml');

// A well-configured container and Deployment: passes every rule.
const goodContainer = (name = 'app', extra = {}) => ({
  name, image: `registry.example.com/${name}:1.2.3`, ports: [{ name: 'http', containerPort: 8080 }],
  readinessProbe: { httpGet: { path: '/ready', port: 'http' } }, livenessProbe: { tcpSocket: { port: 8080 } },
  resources: { requests: { cpu: '100m', memory: '128Mi' }, limits: { memory: '128Mi' } },
  securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { drop: ['ALL'] } },
  ...extra,
});
const goodPod = (extra = {}) => ({ containers: [goodContainer()], securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' } }, automountServiceAccountToken: false, ...extra });
const deployment = (name, { ns = 'shop', replicas = 2, pod = goodPod(), labels = { app: name }, metadata = {} } = {}) => ({
  metadata: { name, namespace: ns, uid: `uid-${name}`, resourceVersion: '42', ...metadata },
  spec: { replicas, selector: { matchLabels: labels }, template: { metadata: { labels }, spec: pod } },
  status: { replicas },
});
const pdbFor = (name, labels, spec = { maxUnavailable: 1 }, status = {}) => ({ metadata: { name, namespace: 'shop' }, spec: { selector: { matchLabels: labels }, ...spec }, status });
const baseObjects = (extra = {}) => ({ deployments: [], statefulsets: [], daemonsets: [], jobs: [], cronjobs: [], pods: [], services: [], ingresses: [], poddisruptionbudgets: [], horizontalpodautoscalers: [], resourcequotas: [], limitranges: [], serviceaccounts: [], namespaces: [], nodes: [], ...extra });
const ruleIds = result => [...new Set(result.findings.map(f => f.rule))].sort();
const findingOf = (result, rule) => result.findings.find(f => f.rule === rule);

test('every rule is fully described', () => {
  const ids = new Set();
  for (const rule of RULES) {
    assert.ok(!ids.has(rule.id), `duplicate ${rule.id}`); ids.add(rule.id);
    assert.ok(CATEGORIES.includes(rule.category), rule.id);
    assert.ok(SEVERITIES.includes(rule.severity), rule.id);
    for (const field of ['title', 'why', 'fix']) assert.ok(rule[field]?.length > 10, `${rule.id}.${field}`);
    assert.equal(typeof rule.check, 'function');
  }
  assert.equal(RULE_BY_ID.size, RULES.length);
  for (const category of CATEGORIES) assert.ok(RULES.some(rule => rule.category === category), category);
});

test('a well-configured deployment with a budget passes everything', () => {
  const result = analyze(baseObjects({ deployments: [deployment('api')], poddisruptionbudgets: [pdbFor('api', { app: 'api' })] }), { production: true });
  assert.deepEqual(result.findings, []);
  assert.ok(result.checks.length > 15);
  assert.equal(result.pss[0].level, 'restricted');
  assert.equal(scoreOf(result.checks).score, 100);
});

test('the demo-style deployment: no security context gives the expected findings', () => {
  const pod = { containers: [{ name: 'web', image: 'registry.example.com/shop/web:4.2.1', ports: [{ containerPort: 8080 }], readinessProbe: { tcpSocket: { port: 8080 } }, livenessProbe: { tcpSocket: { port: 8080 } }, resources: { requests: { cpu: '50m', memory: '64Mi' }, limits: { cpu: '250m', memory: '128Mi' } } }], securityContext: {} };
  const result = analyze(baseObjects({ deployments: [deployment('web', { pod })] }));
  assert.deepEqual(ruleIds(result), ['default-sa-token', 'drop-capabilities', 'pdb-missing', 'privilege-escalation', 'readonly-root-fs', 'run-as-root', 'seccomp-missing']);
  assert.equal(result.pss[0].level, 'baseline');
  const escalation = findingOf(result, 'privilege-escalation');
  assert.equal(escalation.id, 'privilege-escalation|deployments|shop|web');
  assert.equal(escalation.kind, 'Deployment');
  assert.deepEqual(escalation.patch, { spec: { template: { spec: { containers: [{ name: 'web', securityContext: { allowPrivilegeEscalation: false } }] } } } });
  assert.deepEqual(findingOf(result, 'run-as-root').patch, { spec: { template: { spec: { securityContext: { runAsNonRoot: true } } } } });
  assert.deepEqual(findingOf(result, 'pdb-missing').manifest, { apiVersion: 'policy/v1', kind: 'PodDisruptionBudget', metadata: { name: 'web', namespace: 'shop' }, spec: { maxUnavailable: 1, selector: { matchLabels: { app: 'web' } } } });
});

test('requests, limits and the node size', () => {
  const pod = goodPod({ containers: [goodContainer('a', { resources: {} }), goodContainer('b', { resources: { limits: { cpu: '1', memory: '1Gi' } } }), goodContainer('c', { resources: { requests: { cpu: '48', memory: '64Mi' }, limits: { memory: '64Mi' } } })] });
  const nodes = [{ metadata: { name: 'n1' }, status: { allocatable: { cpu: '8', memory: '32Gi' } } }, { metadata: { name: 'big' }, spec: { unschedulable: true }, status: { allocatable: { cpu: '96', memory: '256Gi' } } }];
  const result = analyze(baseObjects({ deployments: [deployment('pdf', { pod })], poddisruptionbudgets: [pdbFor('pdf', { app: 'pdf' })], nodes }));
  const requests = findingOf(result, 'requests-missing');
  assert.deepEqual(requests.containers, ['a']); // b has limits, which default the requests
  assert.match(requests.detail, /a: cpu and memory/);
  assert.deepEqual(requests.patch.spec.template.spec.containers, [{ name: 'a', resources: { requests: { cpu: '100m', memory: '128Mi' } } }]);
  const limits = findingOf(result, 'memory-limit-missing');
  assert.deepEqual(limits.containers, ['a']);
  // No usage known: no value is guessed (a limit at the request, or a fixed one, can OOM-kill it).
  assert.equal(limits.patch, undefined);
  assert.match(limits.fix, /No memory usage is known for a, so no value is suggested/);
  const tooBig = findingOf(result, 'requests-exceed-nodes');
  assert.equal(tooBig.severity, 'critical');
  assert.match(tooBig.detail, /CPU 49 cores > 8 cores/); // a: 0, b: 1 (from its limit), c: 48; the cordoned node does not count
  assert.equal(tooBig.patch, undefined);
  // No node list (no permission): the rule is skipped, not failed.
  assert.ok(analyze(baseObjects({ deployments: [deployment('pdf', { pod })], nodes: undefined })).skipped.includes('requests-exceed-nodes'));
});

test('probes: missing ones and ones aimed at an undeclared port', () => {
  const pod = goodPod({ containers: [
    goodContainer('notifications', { readinessProbe: { tcpSocket: { port: 9999 } } }),
    goodContainer('named', { livenessProbe: { httpGet: { path: '/', port: 'metrics' } } }),
    goodContainer('bare', { readinessProbe: undefined, livenessProbe: undefined, ports: [] }),
    goodContainer('undeclared', { ports: undefined, readinessProbe: { tcpSocket: { port: 7000 } } }),
  ] });
  const result = analyze(baseObjects({ deployments: [deployment('n', { pod })], poddisruptionbudgets: [pdbFor('n', { app: 'n' })] }));
  const wrong = findingOf(result, 'probe-port-unknown');
  assert.deepEqual(wrong.containers, ['notifications', 'named']); // a container without declared ports is not judged by number
  assert.match(wrong.detail, /notifications: readiness → 9999/);
  // A name nobody declares can only be wrong; the number may be the port the application listens on.
  assert.deepEqual(wrong.patch.spec.template.spec.containers, [{ name: 'named', livenessProbe: { httpGet: { port: 8080 } } }]);
  assert.deepEqual(findingOf(result, 'readiness-missing').containers, ['bare']);
  assert.deepEqual(findingOf(result, 'liveness-missing').containers, ['bare']);
  // No port to probe: no patch.
  assert.equal(findingOf(result, 'readiness-missing').patch, undefined);
  // Jobs are not expected to have probes.
  const job = { metadata: { name: 'once', namespace: 'shop' }, spec: { ttlSecondsAfterFinished: 60, template: { spec: goodPod({ containers: [goodContainer('x', { readinessProbe: undefined, livenessProbe: undefined })] }) } } };
  assert.deepEqual(ruleIds(analyze(baseObjects({ jobs: [job] }))), []);
});

// Declaring a port is optional in Kubernetes. A kubebuilder operator answers its probes on 8081 and
// declares the 9443 of its webhook.
test('a probe on a port number the container does not declare is reported only while no pod is ready, and without a patch', () => {
  const pod = goodPod({ containers: [goodContainer('manager', { ports: [{ name: 'webhook-server', containerPort: 9443 }], readinessProbe: { httpGet: { path: '/readyz', port: 8081 } }, livenessProbe: { httpGet: { path: '/healthz', port: 8081 } } })] });
  const found = (resource, item) => findingOf(analyze(baseObjects({ [resource]: [item] })), 'probe-port-unknown');
  const operator = (status, replicas = 2) => ({ ...deployment('operator', { replicas, pod }), status });
  assert.equal(found('deployments', operator({ replicas: 2, readyReplicas: 2 })), undefined, 'the probes work');
  assert.equal(found('deployments', operator({ replicas: 2, readyReplicas: 1 })), undefined, 'one ready pod proves the port');
  assert.equal(found('deployments', operator({}, 0)), undefined, 'scaled to zero: nobody can tell');
  assert.equal(found('daemonsets', { ...deployment('agent', { pod }), status: { desiredNumberScheduled: 3, numberReady: 3 } }), undefined);
  const down = found('deployments', operator({ replicas: 2, unavailableReplicas: 2 }));
  assert.equal(down.detail, 'manager: readiness → 8081, liveness → 8081 (declared: 9443)');
  assert.equal(down.patch, undefined, 'httpGet on the TLS port of the webhook would never succeed');
  assert.ok(found('daemonsets', { ...deployment('agent', { pod }), status: { desiredNumberScheduled: 3, numberReady: 0 } }));
  // A port name is looked up in the declared ports, so one that is missing never works.
  const named = goodPod({ containers: [goodContainer('app', { readinessProbe: { httpGet: { path: '/', port: 'metrics' } } })] });
  assert.ok(found('deployments', { ...deployment('named', { pod: named }), status: { replicas: 2, readyReplicas: 2 } }));
});

test('the readiness fix opens a TCP connection, so it takes a TCP port and leaves out a container that has none', () => {
  const missing = (name, ports) => goodContainer(name, { readinessProbe: undefined, ports });
  const pod = goodPod({ containers: [
    missing('jaeger-agent', [{ containerPort: 6831, protocol: 'UDP' }, { containerPort: 5778, protocol: 'TCP' }]),
    missing('dns', [{ containerPort: 53, protocol: 'UDP' }, { containerPort: 8181 }]),
    missing('statsd', [{ containerPort: 8125, protocol: 'UDP' }]),
  ] });
  const finding = findingOf(analyze(baseObjects({ deployments: [deployment('d', { pod })] })), 'readiness-missing');
  assert.deepEqual(finding.containers, ['jaeger-agent', 'dns', 'statsd']);
  assert.deepEqual(finding.patch.spec.template.spec.containers.map(c => [c.name, c.readinessProbe.tcpSocket.port]), [['jaeger-agent', 5778], ['dns', 8181]]);
});

test('image tags', () => {
  const pod = goodPod({ containers: [goodContainer('a', { image: 'nginx' }), goodContainer('b', { image: 'nginx:latest' }), goodContainer('c', { image: 'localhost:5000/team/app' }), goodContainer('d', { image: 'nginx@sha256:abc' }), goodContainer('e', { image: 'localhost:5000/app:2.0' })] });
  const result = analyze(baseObjects({ deployments: [deployment('img', { pod })], poddisruptionbudgets: [pdbFor('img', { app: 'img' })] }));
  assert.deepEqual(findingOf(result, 'image-latest').containers, ['a', 'b', 'c']);
  assert.equal(findingOf(result, 'image-latest').patch, undefined);
});

test('security context rules and their patches', () => {
  const pod = {
    hostNetwork: true, hostPID: true, volumes: [{ name: 'root', hostPath: { path: '/' } }, { name: 'tmp', emptyDir: {} }],
    securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' } }, automountServiceAccountToken: false,
    containers: [
      goodContainer('priv', { securityContext: { privileged: true, capabilities: { drop: ['ALL'] }, readOnlyRootFilesystem: true } }),
      goodContainer('caps', { ports: [{ containerPort: 80, hostPort: 80 }], readinessProbe: { tcpSocket: { port: 80 } }, livenessProbe: undefined, securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { add: ['cap_sys_admin', 'NET_BIND_SERVICE', 'NET_ADMIN'], drop: ['ALL'] } } }),
    ],
  };
  const result = analyze(baseObjects({ daemonsets: [{ metadata: { name: 'agent', namespace: 'platform' }, spec: { selector: { matchLabels: { app: 'agent' } }, template: { metadata: { labels: { app: 'agent' } }, spec: pod } } }] }));
  assert.deepEqual(ruleIds(result), ['dangerous-capabilities', 'host-namespaces', 'host-path', 'host-port', 'liveness-missing', 'privilege-escalation', 'privileged']);
  assert.equal(result.findings[0].severity, 'critical');
  assert.deepEqual(findingOf(result, 'privileged').patch, { spec: { template: { spec: { containers: [{ name: 'priv', securityContext: { privileged: false } }] } } } });
  assert.deepEqual(findingOf(result, 'host-namespaces').patch, { spec: { template: { spec: { hostNetwork: false, hostPID: false } } } });
  assert.match(findingOf(result, 'dangerous-capabilities').detail, /caps: cap_sys_admin, NET_ADMIN/);
  assert.deepEqual(findingOf(result, 'dangerous-capabilities').patch.spec.template.spec.containers[0].securityContext.capabilities.add, ['NET_BIND_SERVICE']);
  assert.equal(findingOf(result, 'host-path').detail, 'root: /');
  // allowPrivilegeEscalation cannot be false on a privileged container: no patch until that is fixed.
  assert.equal(findingOf(result, 'privilege-escalation').patch, undefined);
  const level = podSecurityLevel(pod);
  assert.equal(level.level, 'privileged');
  for (const reason of ['hostNetwork', 'hostPID', 'privileged container', 'hostPath volume', 'hostPort']) assert.ok(level.baseline.includes(reason), reason);
  assert.ok(level.baseline.some(reason => /SYS_ADMIN, NET_ADMIN/.test(reason)));
});

test('run as root: explicit root user is not patched, a container override is', () => {
  const root = analyze(baseObjects({ deployments: [deployment('r', { replicas: 1, pod: goodPod({ securityContext: { runAsUser: 0, seccompProfile: { type: 'RuntimeDefault' } } }) })] }));
  assert.match(findingOf(root, 'run-as-root').detail, /runAsUser: 0/);
  assert.equal(findingOf(root, 'run-as-root').patch, undefined);
  const override = analyze(baseObjects({ deployments: [deployment('o', { replicas: 1, pod: goodPod({ containers: [goodContainer('app', { securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { drop: ['ALL'] }, runAsNonRoot: false } })] }) })] }));
  assert.deepEqual(findingOf(override, 'run-as-root').patch.spec.template.spec, { securityContext: { runAsNonRoot: true }, containers: [{ name: 'app', securityContext: { runAsNonRoot: true } }] });
});

test('seccomp and service account token', () => {
  const pod = goodPod({ securityContext: { runAsNonRoot: true }, automountServiceAccountToken: undefined, containers: [goodContainer('a'), goodContainer('b', { securityContext: { ...goodContainer().securityContext, seccompProfile: { type: 'Unconfined' } } })] });
  const result = analyze(baseObjects({ deployments: [deployment('s', { replicas: 1, pod })] }));
  const seccomp = findingOf(result, 'seccomp-missing');
  assert.match(seccomp.detail, /Unconfined in b/);
  assert.deepEqual(seccomp.patch.spec.template.spec, { securityContext: { seccompProfile: { type: 'RuntimeDefault' } }, containers: [{ name: 'b', securityContext: { seccompProfile: { type: 'RuntimeDefault' } } }] });
  assert.ok(findingOf(result, 'default-sa-token'));
  assert.equal(podSecurityLevel(pod).level, 'privileged'); // Unconfined is a baseline violation
  // The default ServiceAccount of the namespace opts out: no finding. Its own ServiceAccount: not applicable.
  const optedOut = analyze(baseObjects({ deployments: [deployment('s', { replicas: 1, pod })], serviceaccounts: [{ metadata: { name: 'default', namespace: 'shop' }, automountServiceAccountToken: false }] }));
  assert.equal(findingOf(optedOut, 'default-sa-token'), undefined);
  const own = analyze(baseObjects({ deployments: [deployment('s', { replicas: 1, pod: { ...pod, serviceAccountName: 'shop-api' } })] }));
  assert.equal(own.checks.filter(c => c.rule === 'default-sa-token').length, 0);
});

test('Pod Security Standards levels follow the upstream definitions', () => {
  assert.equal(podSecurityLevel(goodPod()).level, 'restricted');
  assert.equal(podSecurityLevel({ containers: [{ name: 'a' }] }).level, 'baseline');
  const restrictedWith = extra => podSecurityLevel(goodPod(extra));
  assert.equal(restrictedWith({ volumes: [{ name: 'cfg', configMap: { name: 'x' } }, { name: 'data', persistentVolumeClaim: { claimName: 'd' } }] }).level, 'restricted');
  assert.deepEqual(restrictedWith({ volumes: [{ name: 'nfs', nfs: { server: 'x', path: '/' } }] }).restricted, ['volume types (nfs)']);
  assert.equal(restrictedWith({ securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' }, sysctls: [{ name: 'kernel.msgmax', value: '1' }] } }).level, 'privileged');
  assert.equal(restrictedWith({ securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' }, sysctls: [{ name: 'net.ipv4.tcp_syncookies', value: '1' }] } }).level, 'restricted');
  assert.equal(restrictedWith({ securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' }, seLinuxOptions: { type: 'spc_t' } } }).level, 'privileged');
  assert.equal(restrictedWith({ securityContext: { runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' }, seLinuxOptions: { type: 'container_t', level: 's0:c1' } } }).level, 'restricted');
  assert.equal(podSecurityLevel(goodPod(), { annotations: { 'container.apparmor.security.beta.kubernetes.io/app': 'unconfined' } }).level, 'privileged');
  assert.equal(podSecurityLevel(goodPod(), { annotations: { 'container.apparmor.security.beta.kubernetes.io/app': 'localhost/my' } }).level, 'restricted');
  // Container-level seccomp on every container satisfies restricted without a pod-level one.
  const perContainer = goodPod({ securityContext: { runAsNonRoot: true }, containers: [goodContainer('a', { securityContext: { ...goodContainer().securityContext, seccompProfile: { type: 'Localhost', localhostProfile: 'p.json' } } })] });
  assert.equal(podSecurityLevel(perContainer).level, 'restricted');
  // Adding NET_BIND_SERVICE is allowed in restricted, CHOWN only in baseline.
  const withCap = cap => goodPod({ containers: [goodContainer('a', { securityContext: { ...goodContainer().securityContext, capabilities: { drop: ['ALL'], add: [cap] } } })] });
  assert.equal(podSecurityLevel(withCap('NET_BIND_SERVICE')).level, 'restricted');
  assert.equal(podSecurityLevel(withCap('CHOWN')).level, 'baseline');
  assert.equal(podSecurityLevel(withCap('NET_RAW')).level, 'privileged');
  // Init and ephemeral containers count too; runAsUser 0 is never restricted.
  assert.equal(podSecurityLevel(goodPod({ initContainers: [{ name: 'init', securityContext: { privileged: true } }] })).level, 'privileged');
  assert.equal(podSecurityLevel(goodPod({ ephemeralContainers: [{ name: 'debug' }] })).level, 'baseline');
  assert.ok(restrictedWith({ securityContext: { runAsNonRoot: true, runAsUser: 0, seccompProfile: { type: 'RuntimeDefault' } } }).restricted.includes('runAsUser 0'));
  assert.equal(podSecurityLevel({ ...goodPod(), containers: [goodContainer('a', { securityContext: { ...goodContainer().securityContext, procMount: 'Unmasked' } })] }).level, 'privileged');
});

test('replicas, budgets and autoscalers', () => {
  const single = deployment('solo', { replicas: 1 });
  assert.ok(findingOf(analyze(baseObjects({ deployments: [single] }), { production: true }), 'single-replica-production'));
  assert.deepEqual(findingOf(analyze(baseObjects({ deployments: [single] }), { production: true }), 'single-replica-production').patch, { spec: { replicas: 2 } });
  assert.equal(findingOf(analyze(baseObjects({ deployments: [single] }), { production: false }), 'single-replica-production'), undefined);
  const hpa = (target, min, max, ns = 'shop') => ({ metadata: { name: `${target}-hpa`, namespace: ns }, spec: { scaleTargetRef: { kind: 'Deployment', name: target }, minReplicas: min, maxReplicas: max } });
  // An autoscaler owns the replica count.
  assert.equal(findingOf(analyze(baseObjects({ deployments: [single], horizontalpodautoscalers: [hpa('solo', 2, 5)] }), { production: true }), 'single-replica-production'), undefined);
  // No HPA list: cannot tell, so skipped.
  assert.ok(analyze(baseObjects({ deployments: [single], horizontalpodautoscalers: undefined }), { production: true }).skipped.includes('single-replica-production'));

  const fixed = analyze(baseObjects({ deployments: [single], horizontalpodautoscalers: [hpa('solo', 3, 3), hpa('ghost', 1, 4)] }));
  assert.deepEqual(findingOf(fixed, 'hpa-no-range').patch, { spec: { maxReplicas: 6 } });
  assert.equal(findingOf(fixed, 'hpa-no-range').name, 'solo-hpa');
  assert.equal(findingOf(fixed, 'hpa-target-missing').name, 'ghost-hpa');
  assert.equal(findingOf(fixed, 'hpa-target-missing').detail, 'Deployment ghost not found');

  const web = deployment('web', { replicas: 3 });
  assert.ok(findingOf(analyze(baseObjects({ deployments: [web], poddisruptionbudgets: [pdbFor('other', { app: 'other' })] })), 'pdb-missing'));
  assert.equal(findingOf(analyze(baseObjects({ deployments: [web], poddisruptionbudgets: [pdbFor('web', { app: 'web' })] })), 'pdb-missing'), undefined);
  const blocking = analyze(baseObjects({ poddisruptionbudgets: [
    pdbFor('zero', { app: 'a' }, { maxUnavailable: 0 }),
    pdbFor('all', { app: 'b' }, { minAvailable: 3 }, { expectedPods: 3 }),
    pdbFor('pct', { app: 'c' }, { minAvailable: '100%' }, { expectedPods: 1 }),
    pdbFor('ok', { app: 'd' }, { minAvailable: 1 }, { expectedPods: 2 }),
  ] }));
  const byName = Object.fromEntries(blocking.findings.filter(f => f.rule === 'pdb-blocks-disruption').map(f => [f.name, f]));
  assert.deepEqual(Object.keys(byName).sort(), ['all', 'pct', 'zero']);
  assert.deepEqual(byName.zero.patch, { spec: { maxUnavailable: 1 } });
  assert.deepEqual(byName.all.patch, { spec: { minAvailable: 2 } });
  assert.equal(byName.pct.patch, undefined); // one pod: the fix is more replicas, not a different budget
});

test('services, ingresses, CronJobs, Jobs and namespaces', () => {
  const pods = [{ metadata: { name: 'web-1', namespace: 'shop', labels: { app: 'web' } } }];
  const services = [
    { metadata: { name: 'web', namespace: 'shop' }, spec: { selector: { app: 'web' } } },
    { metadata: { name: 'old', namespace: 'shop' }, spec: { selector: { app: 'gone' } } },
    { metadata: { name: 'external', namespace: 'shop' }, spec: { type: 'ExternalName', externalName: 'x.example.com' } },
    { metadata: { name: 'manual', namespace: 'shop' }, spec: {} },
  ];
  const ingresses = [{ metadata: { name: 'edge', namespace: 'shop' }, spec: { rules: [{ http: { paths: [{ backend: { service: { name: 'web' } } }, { backend: { service: { name: 'api' } } }] } }], defaultBackend: { service: { name: 'fallback' } } } }];
  const cronjobs = [
    { metadata: { name: 'warm', namespace: 'shop' }, spec: { concurrencyPolicy: 'Allow', successfulJobsHistoryLimit: 50, jobTemplate: { spec: { template: { spec: goodPod() } } } } },
    { metadata: { name: 'tidy', namespace: 'shop' }, spec: { concurrencyPolicy: 'Forbid', jobTemplate: { spec: { template: { spec: goodPod() } } } } },
  ];
  const jobs = [
    { metadata: { name: 'migrate', namespace: 'shop' }, spec: { template: { spec: goodPod() } } },
    { metadata: { name: 'warm-123', namespace: 'shop', ownerReferences: [{ kind: 'CronJob', name: 'warm' }] }, spec: { template: { spec: goodPod() } } },
  ];
  const namespaces = [{ metadata: { name: 'shop' } }, { metadata: { name: 'empty' } }, { metadata: { name: 'kube-system' } }];
  const result = analyze(baseObjects({ pods, services, ingresses, cronjobs, jobs, namespaces, limitranges: [{ metadata: { name: 'd', namespace: 'shop' } }] }));
  const of = rule => result.findings.filter(f => f.rule === rule).map(f => f.name);
  assert.deepEqual(of('service-selects-nothing'), ['old']);
  assert.deepEqual(of('ingress-backend-missing'), ['edge']);
  assert.equal(findingOf(result, 'ingress-backend-missing').detail, 'Missing: fallback, api');
  assert.deepEqual(of('cronjob-concurrency'), ['warm']);
  assert.deepEqual(findingOf(result, 'cronjob-concurrency').patch, { spec: { concurrencyPolicy: 'Forbid' } });
  assert.deepEqual(findingOf(result, 'cronjob-history').patch, { spec: { successfulJobsHistoryLimit: 3, failedJobsHistoryLimit: 1 } });
  assert.deepEqual(of('job-ttl-missing'), ['migrate']); // the CronJob's own Job is judged through the CronJob
  // Only namespaces that run something are checked, never kube-* unless asked.
  assert.deepEqual(of('namespace-no-quota'), ['shop']);
  assert.deepEqual(of('namespace-no-limitrange'), []);
  const noLimits = analyze(baseObjects({ jobs, namespaces }));
  assert.equal(findingOf(noLimits, 'namespace-no-limitrange').manifest.kind, 'LimitRange');
  assert.equal(findingOf(noLimits, 'namespace-no-limitrange').namespace, 'shop');
  // The CronJob's pod template is at spec.jobTemplate.spec.template.
  const loose = analyze(baseObjects({ cronjobs: [{ metadata: { name: 'c', namespace: 'shop' }, spec: { concurrencyPolicy: 'Forbid', jobTemplate: { spec: { template: { spec: goodPod({ containers: [goodContainer('x', { securityContext: { readOnlyRootFilesystem: true, capabilities: { drop: ['ALL'] } } })] }) } } } } }] }));
  assert.deepEqual(findingOf(loose, 'privilege-escalation').patch, { spec: { jobTemplate: { spec: { template: { spec: { containers: [{ name: 'x', securityContext: { allowPrivilegeEscalation: false } }] } } } } } });
});

// A LimitRange works on every container created after it: what the container leaves out gets the default.
// A default limit below what a container uses kills it, and one below what it requests refuses its pod.
const withDefaults = (container, range) => ({ requests: { ...range.defaultRequest, ...container.resources?.requests }, limits: { ...range.default, ...container.resources?.limits } });
test('the suggested LimitRange gives no container a limit it did not ask for', () => {
  const pod = goodPod({ containers: [goodContainer('prometheus', { resources: { requests: { cpu: '500m', memory: '2Gi' } } }), goodContainer('exporter', { resources: {} })] });
  const finding = findingOf(analyze(baseObjects({ deployments: [deployment('prometheus', { ns: 'monitoring', pod })], namespaces: [{ metadata: { name: 'monitoring' } }] })), 'namespace-no-limitrange');
  assert.equal(finding.manifest.metadata.namespace, 'monitoring');
  const [range] = finding.manifest.spec.limits;
  assert.equal(range.type, 'Container');
  const [prometheus, exporter] = pod.containers.map(c => withDefaults(c, range));
  assert.deepEqual(prometheus, { requests: { cpu: '500m', memory: '2Gi' }, limits: {} });
  assert.deepEqual(exporter, { requests: { cpu: '100m', memory: '128Mi' }, limits: {} }, 'a container without requests gets them');
  assert.match(finding.fix, /no default memory limit/, 'the fix says why there is none');
});

test('scope: namespace filter, system namespaces, bare pods', () => {
  const objects = baseObjects({
    deployments: [deployment('a', { replicas: 1, ns: 'shop', pod: { containers: [{ name: 'x', image: 'x:1' }] } }), deployment('dns', { replicas: 1, ns: 'kube-system', pod: { containers: [{ name: 'x', image: 'x:1' }] } })],
    pods: [
      { metadata: { name: 'debug', namespace: 'shop' }, spec: { containers: [{ name: 'sh', image: 'busybox', securityContext: { privileged: true } }] }, status: { phase: 'Running' } },
      { metadata: { name: 'a-123', namespace: 'shop', ownerReferences: [{ kind: 'ReplicaSet', name: 'a-1' }] }, spec: { containers: [{ name: 'x', securityContext: { privileged: true } }] }, status: { phase: 'Running' } },
      { metadata: { name: 'done', namespace: 'shop' }, spec: { containers: [{ name: 'x', securityContext: { privileged: true } }] }, status: { phase: 'Succeeded' } },
    ],
  });
  const all = analyze(objects);
  assert.ok(!all.findings.some(f => f.namespace === 'kube-system'));
  assert.ok(analyze(objects, { includeSystem: true }).findings.some(f => f.namespace === 'kube-system'));
  assert.ok(analyze(objects, { namespace: 'kube-system' }).findings.every(f => f.namespace === 'kube-system'));
  const privileged = all.findings.filter(f => f.rule === 'privileged');
  assert.deepEqual(privileged.map(f => `${f.kind}/${f.name}`), ['Pod/debug']);
  assert.equal(privileged[0].patch, undefined); // a running pod cannot be patched
  assert.ok(isSystemNamespace('kube-public') && !isSystemNamespace('shop'));
});

test('score, grade, categories and suppression', () => {
  assert.equal(gradeOf(95), 'A'); assert.equal(gradeOf(80), 'B'); assert.equal(gradeOf(79), 'C'); assert.equal(gradeOf(60), 'D'); assert.equal(gradeOf(59), 'F'); assert.equal(gradeOf(null), '—');
  const checks = [
    { id: 'c1', namespace: 'a', category: 'Security', severity: 'critical', failed: true },
    { id: 'c2', namespace: 'a', category: 'Security', severity: 'warning', failed: false },
    { id: 'c3', namespace: 'b', category: 'Reliability', severity: 'info', failed: true },
    { id: 'c4', namespace: 'b', category: 'Reliability', severity: 'warning', failed: false },
  ];
  const score = scoreOf(checks);
  // passed weight 3 + 3 = 6 of 10 + 3 + 1 + 3 = 17
  assert.equal(score.score, Math.round(600 / 17));
  assert.equal(score.grade, 'F');
  assert.equal(score.critical, 1); assert.equal(score.info, 1); assert.equal(score.warning, 0);
  assert.equal(score.categories.Security.score, Math.round(300 / 13));
  assert.equal(score.categories.Reliability.score, 75);
  assert.equal(score.categories.Efficiency.score, null);
  assert.deepEqual(score.namespaces.map(n => [n.namespace, n.score]), [['a', 23], ['b', 75]]);
  const suppressed = scoreOf(checks, new Set(['c1']));
  assert.equal(suppressed.score, Math.round(1600 / 17));
  assert.equal(suppressed.critical, 0);
  assert.equal(scoreOf([]).score, null);
  assert.deepEqual(WEIGHTS, { critical: 10, warning: 3, info: 1 });
});

test('object summary and PSS counts', () => {
  const objects = baseObjects({ deployments: [deployment('good'), deployment('bad', { pod: { containers: [{ name: 'x', image: 'x', securityContext: { privileged: true } }] } })] });
  const result = analyze(objects);
  const bad = objectSummary(result, 'deployments', 'shop', 'bad');
  assert.equal(bad.findings[0].rule, 'privileged');
  assert.equal(bad.pss.level, 'privileged');
  assert.ok(bad.score < 60);
  const good = objectSummary(result, 'deployments', 'shop', 'good');
  assert.deepEqual(good.findings.map(f => f.rule), ['pdb-missing']);
  const hidden = objectSummary(result, 'deployments', 'shop', 'good', new Set(['pdb-missing|deployments|shop|good']));
  assert.deepEqual(hidden.findings, []); assert.equal(hidden.score, 100);
  assert.deepEqual(pssCounts(result.pss), { privileged: 1, baseline: 0, restricted: 1 });
});

test('filtering and grouping findings', () => {
  const result = analyze(baseObjects({ deployments: [deployment('api', { pod: { containers: [{ name: 'x', image: 'x', securityContext: { privileged: true } }] } }), deployment('web', { pod: { containers: [{ name: 'y', image: 'y:latest' }] } })] }));
  const all = result.findings;
  assert.ok(filterFindings(all, { severities: new Set(['critical']) }).every(f => f.severity === 'critical'));
  assert.ok(filterFindings(all, { categories: new Set(['Efficiency']) }).every(f => f.category === 'Efficiency'));
  assert.deepEqual([...new Set(filterFindings(all, { text: 'web latest' }).map(f => f.rule))], ['image-latest']);
  const suppressed = new Set([all[0].id]);
  assert.equal(filterFindings(all, { suppressed }).length, all.length - 1);
  assert.equal(filterFindings(all, { suppressed, showSuppressed: true }).length, all.length);
  const byRule = groupFindings(all, 'rule');
  assert.equal(byRule[0].rule.id, 'privileged'); // the worst first
  assert.ok(byRule.find(g => g.rule.id === 'pdb-missing').findings.length === 2);
  const byWorkload = groupFindings(all, 'workload');
  assert.deepEqual(byWorkload.map(g => g.name), ['api', 'web']);
  assert.equal(byWorkload[0].kind, 'Deployment');
});

// T-037: every patch a rule proposes is copied without a quote of either kind, and kubectl's YAML reader
// gives back exactly the patch.
test('a copied patch has no quotes and reads back as the same patch', () => {
  const patches = [{ spec: { replicas: 2 } }, { spec: { maxUnavailable: 1, concurrencyPolicy: 'Forbid', suspend: false, x: null } },
    { spec: { template: { spec: { containers: [{ name: 'app', resources: { limits: { memory: '384Mi', cpu: '1500m' } }, securityContext: { capabilities: { add: ['NET_BIND_SERVICE'], drop: ['ALL'] } }, livenessProbe: { httpGet: { path: '/healthz', port: 'http' } } }],
      topologySpreadConstraints: [{ maxSkew: 1, topologyKey: 'kubernetes.io/hostname', whenUnsatisfiable: 'ScheduleAnyway', labelSelector: { matchLabels: { 'app.kubernetes.io/name': 'api-v2' } } }] } } } }];
  for (const patch of patches) {
    const text = patchText({ resource: 'deployments', namespace: 'shop', name: 'api', patch });
    assert.ok(!/["'‘’]/.test(text.replace(/ -p '(.*)'$/, ' -p $1')), text);
    assert.deepEqual(YAML.parse(text.match(/ -p '(.*)'$/)[1], { version: '1.1' }), patch);
  }
  // kubectl reads an argument that starts with { as JSON, so a patch with two top-level fields is not copied.
  assert.throws(() => patchText({ resource: 'deployments', name: 'x', patch: { metadata: { labels: { a: 'b' } }, spec: { replicas: 2 } } }), /more than one top-level field/);
  // A quantity that YAML could read as a number is not plain.
  assert.throws(() => patchText({ resource: 'deployments', name: 'x', patch: { spec: { cpu: '1' } } }), /"1" in this patch/);
});

test('patch text for the clipboard', () => {
  const text = patchText({ resource: 'deployments', namespace: 'shop', name: 'api', patch: { spec: { replicas: 2 } } }, 'prod-eu');
  assert.equal(text, `kubectl --context=prod-eu -n shop patch deployments api --type=strategic -p 'spec: {replicas: 2}'`);
  assert.equal(patchText({ resource: 'deployments', namespace: 'shop', name: 'x', patch: { a: 1 } }, 'prod eu'), `kubectl '--context=prod eu' -n shop patch deployments x --type=strategic -p 'a: 1'`);
  // T-037: Windows PowerShell 5.1 drops the double quotes of a JSON argument, and a value holding
  // `" --context=prod "` became arguments of its own. A value that is not a plain word is refused.
  for (const bad of ["it's", 'NET_RAW" --context=prod "x', 'a b', 'true', '2', '2026-12-15', 'a:b', '', '{x}', 'a,b', '#x', '-x', '$(x)', '`x`', 'a\\']) {
    assert.throws(() => patchText({ resource: 'deployments', namespace: 'shop', name: 'x', patch: { a: [bad] } }), /^Error: Not copied: .* in this patch is not a plain word.*Fix…/, JSON.stringify(bad));
  }
  assert.throws(() => patchText({ resource: 'deployments', namespace: 'shop', name: 'x', patch: { a: 1 } }, 'a\u2019; calc; \u2019'), /Not copied: the context name/);
  assert.equal(YAML.parse(patchText({ manifest: { kind: 'LimitRange', metadata: { name: 'd' } } })).kind, 'LimitRange');
  assert.equal(patchText({ resource: 'deployments', name: 'x' }), '');
});

test('managed-by detection', () => {
  assert.equal(managedBy({ metadata: { labels: { 'app.kubernetes.io/managed-by': 'Helm' } } }), 'Helm');
  assert.equal(managedBy({ metadata: { annotations: { 'argocd.argoproj.io/tracking-id': 'payments:apps/Deployment:payments/api' } } }), 'Argo CD');
  assert.equal(managedBy({ metadata: { labels: { app: 'x' } } }), '');
});

test('YAML writer round-trips through a real YAML parser', () => {
  const value = {
    apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: 'api', labels: { 'app.kubernetes.io/name': 'api', version: '1.10', on: 'yes' }, annotations: { 'prometheus.io/scrape': 'true', note: 'a: b # not a comment', empty: '' } },
    spec: { replicas: 2, paused: false, ratio: 0.5, nothing: null, list: [], map: {}, nested: [[1, 2], []],
      template: { spec: { containers: [{ name: 'app', image: 'registry.example.com/app:1.2', args: ['--port=8080', '-v', '0', 'multi\nline', "quote's \"double\""], ports: [{ containerPort: 8080 }], resources: { limits: { cpu: '250m', memory: '128Mi' } } }, { name: 'empty', env: [] }] } } },
    'with space': '~', star: '*', dash: '- x', colon: 'http://x',
  };
  const text = toYAML(value);
  assert.deepEqual(YAML.parse(text), JSON.parse(JSON.stringify(value)));
  assert.match(text, /^apiVersion: apps\/v1\nkind: Deployment\nmetadata:\n {2}name: api\n/);
  assert.match(text, /\n {6}containers:\n {6}- name: app\n {8}image: registry.example.com\/app:1.2\n/);
  assert.match(text, /cpu: 250m\n {12}memory: 128Mi\n/);
  assert.match(text, /version: "1.10"\n {4}"on": "yes"/);
  assert.deepEqual(YAML.parse(toYAML({ 1: 'numeric key', 'a:': 'x:' })), { 1: 'numeric key', 'a:': 'x:' });
  assert.equal(toYAML([]), '[]\n');
  assert.equal(toYAML('true'), '"true"\n');
});

// ---- Checks on tonight's modules: autoscaler requests, CronJob deadlines, Ingress certificates ----
const NOW = Date.parse('2026-12-15T12:20:00Z');
const hpaOn = (target, metrics, extra = {}) => ({ metadata: { name: `${target}-hpa`, namespace: 'shop' }, spec: { scaleTargetRef: { kind: 'Deployment', name: target }, minReplicas: 2, maxReplicas: 6, metrics, ...extra } });
const cpuUtil = [{ type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 70 } } }];

test('an autoscaler that scales on CPU utilization needs a CPU request on every container of its target', () => {
  const bare = goodPod({ containers: [goodContainer('app', { resources: { limits: { memory: '128Mi' } } }), goodContainer('sidecar')] });
  const result = analyze(baseObjects({ deployments: [deployment('api', { pod: bare }), deployment('web')], horizontalpodautoscalers: [hpaOn('api', cpuUtil), hpaOn('web', cpuUtil)] }));
  assert.equal(findingOf(result, 'hpa-request-missing').name, 'api-hpa');
  assert.equal(findingOf(result, 'hpa-request-missing').detail, 'Deployment api: no request in app (cpu)');
  assert.equal(result.findings.filter(f => f.rule === 'hpa-request-missing').length, 1, 'web has its requests');
  // v1's targetCPUUtilizationPercentage counts too; an average value does not divide by the request.
  const v1 = analyze(baseObjects({ deployments: [deployment('api', { pod: bare })], horizontalpodautoscalers: [hpaOn('api', undefined, { targetCPUUtilizationPercentage: 80 })] }));
  assert.ok(findingOf(v1, 'hpa-request-missing'));
  const average = [{ type: 'Resource', resource: { name: 'cpu', target: { type: 'AverageValue', averageValue: '200m' } } }];
  assert.equal(findingOf(analyze(baseObjects({ deployments: [deployment('api', { pod: bare })], horizontalpodautoscalers: [hpaOn('api', average)] })), 'hpa-request-missing'), undefined);
  // A pod gets a request equal to its limit when it sets the limit alone, and that is what is divided by.
  const limited = goodPod({ containers: [goodContainer('app', { resources: { limits: { cpu: '500m', memory: '256Mi' } } })] });
  assert.equal(findingOf(analyze(baseObjects({ deployments: [deployment('api', { pod: limited })], horizontalpodautoscalers: [hpaOn('api', cpuUtil)] })), 'hpa-request-missing'), undefined);
  // A missing target is hpa-target-missing's finding, not this one.
  assert.equal(findingOf(analyze(baseObjects({ horizontalpodautoscalers: [hpaOn('ghost', cpuUtil)] })), 'hpa-request-missing'), undefined);
});

test('a CronJob that missed its last run without startingDeadlineSeconds gets a deadline; the clock comes from the caller', () => {
  const cron = (name, spec = {}, status = {}) => ({ metadata: { name, namespace: 'shop', creationTimestamp: '2026-11-01T00:00:00Z' }, spec: { schedule: '0 * * * *', concurrencyPolicy: 'Forbid', successfulJobsHistoryLimit: 3, failedJobsHistoryLimit: 1, jobTemplate: { spec: { template: { spec: goodPod({ restartPolicy: 'OnFailure' }) } } }, ...spec }, status });
  const late = { lastScheduleTime: '2026-12-15T09:00:00Z' }; // the 10:00, 11:00 and 12:00 runs did not start
  const objects = baseObjects({ cronjobs: [cron('late', {}, late), cron('ontime', {}, { lastScheduleTime: '2026-12-15T12:00:00Z' }), cron('bounded', { startingDeadlineSeconds: 120 }, late), cron('paused', { suspend: true }, late)] });
  const result = analyze(objects, { now: NOW });
  assert.deepEqual(result.findings.filter(f => f.rule === 'cronjob-missed-no-deadline').map(f => f.name), ['late']);
  assert.deepEqual(findingOf(result, 'cronjob-missed-no-deadline').patch, { spec: { startingDeadlineSeconds: 300 } });
  assert.equal(findingOf(analyze(objects), 'cronjob-missed-no-deadline'), undefined, 'without a time it does not apply');
});

const tlsSecret = (name, cert) => ({ metadata: { name, namespace: 'shop' }, type: 'kubernetes.io/tls', dataKeys: ['tls.crt', 'tls.key'], tlsCertificate: { notAfter: '2027-06-01T00:00:00Z', subject: `CN=${name}`, issuer: 'CN=Example CA', dnsNames: [], selfSigned: false, ...cert } });
const tlsIngress = (name, tls) => ({ metadata: { name, namespace: 'shop' }, spec: { tls, rules: [] } });

test('an Ingress whose certificate does not name one of its hosts is critical; wildcards cover one label', () => {
  const secrets = [tlsSecret('shop-tls', { dnsNames: ['shop.example.com', '*.api.example.com'] })];
  const ingresses = [
    tlsIngress('good', [{ hosts: ['shop.example.com', 'v1.api.example.com', 'SHOP.example.com'], secretName: 'shop-tls' }]),
    tlsIngress('bad', [{ hosts: ['www.example.com', 'a.b.api.example.com', 'api.example.com'], secretName: 'shop-tls' }]),
    tlsIngress('unknown-secret', [{ hosts: ['x.example.com'], secretName: 'missing' }]),
  ];
  const result = analyze(baseObjects({ secrets, ingresses }));
  assert.deepEqual(result.findings.filter(f => f.rule === 'ingress-cert-wrong-host').map(f => f.name), ['bad']);
  assert.match(findingOf(result, 'ingress-cert-wrong-host').detail, /^Not named: www\.example\.com \(Secret shop-tls: shop\.example\.com, \*\.api\.example\.com\); a\.b\.api\.example\.com .*; api\.example\.com /);
  assert.ok(result.skipped.length === 0 || !result.skipped.includes('ingress-cert-wrong-host'));
  assert.ok(analyze(baseObjects({ ingresses })).skipped.includes('ingress-cert-wrong-host'), 'without the Secrets list (RBAC) it is skipped, not passed');
});

test('a self-signed Ingress certificate is a finding on production clusters only', () => {
  const objects = baseObjects({ secrets: [tlsSecret('self', { dnsNames: ['shop.example.com'], selfSigned: true }), tlsSecret('ca', { dnsNames: ['shop.example.com'] })],
    ingresses: [tlsIngress('selfie', [{ hosts: ['shop.example.com'], secretName: 'self' }]), tlsIngress('trusted', [{ hosts: ['shop.example.com'], secretName: 'ca' }])] });
  assert.deepEqual(analyze(objects, { production: true }).findings.filter(f => f.rule === 'ingress-cert-self-signed').map(f => [f.name, f.detail]), [['selfie', 'Self-signed: self']]);
  assert.equal(findingOf(analyze(objects), 'ingress-cert-self-signed'), undefined);
});

test('where replicas run: one node, one zone, all on spot in production', () => {
  const node = (name, zone, labels = {}, spec = {}) => ({ metadata: { name, labels: { 'kubernetes.io/hostname': name, 'topology.kubernetes.io/zone': zone, ...labels } }, spec });
  const rsPod = (deploy, i, nodeName, { ready = true, ns = 'shop' } = {}) => ({
    metadata: { name: `${deploy}-5d8f7c9b4-${i}`, namespace: ns, labels: { app: deploy, 'pod-template-hash': '5d8f7c9b4' }, ownerReferences: [{ kind: 'ReplicaSet', name: `${deploy}-5d8f7c9b4`, controller: true }] },
    spec: { nodeName }, status: { phase: 'Running', conditions: [{ type: 'Ready', status: ready ? 'True' : 'False' }] },
  });
  const nodes = [node('n1', 'europe-west1-b'), node('n2', 'europe-west1-b'), node('n3', 'europe-west1-c')];
  const objects = baseObjects({
    nodes,
    deployments: [deployment('api'), deployment('web'), deployment('cart'), deployment('solo', { replicas: 1 }), deployment('half')],
    pods: [rsPod('api', 'a', 'n1'), rsPod('api', 'b', 'n1'), rsPod('web', 'a', 'n1'), rsPod('web', 'b', 'n2'), rsPod('cart', 'a', 'n1'), rsPod('cart', 'b', 'n3'), rsPod('solo', 'a', 'n1'),
      rsPod('half', 'a', 'n1'), rsPod('half', 'b', 'n2', { ready: false })],
  });
  const result = analyze(objects);
  assert.deepEqual(result.findings.filter(f => f.rule === 'replicas-one-node').map(f => f.name), ['api'], 'web and cart are spread, solo has one replica, half has one ready');
  assert.equal(findingOf(result, 'replicas-one-node').detail, '2 ready replicas on n1');
  assert.deepEqual(findingOf(result, 'replicas-one-node').patch, { spec: { template: { spec: { topologySpreadConstraints: [{ maxSkew: 1, topologyKey: 'kubernetes.io/hostname', whenUnsatisfiable: 'ScheduleAnyway', labelSelector: { matchLabels: { app: 'api' } } }] } } } });
  assert.deepEqual(result.findings.filter(f => f.rule === 'replicas-one-zone').map(f => f.name), ['web'], 'api is the one-node finding, cart spans two zones');
  assert.equal(findingOf(result, 'replicas-one-zone').detail, '2 ready replicas in europe-west1-b');
  // One schedulable worker (the other is cordoned, a control plane is tainted) or one zone: nothing to spread over.
  const single = baseObjects({ ...objects, nodes: [node('n1', 'z'), node('n2', 'z', {}, { unschedulable: true }), node('cp', 'z', {}, { taints: [{ key: 'node-role.kubernetes.io/control-plane', effect: 'NoSchedule' }] })] });
  assert.equal(findingOf(analyze(single), 'replicas-one-node'), undefined);
  assert.equal(findingOf(analyze(baseObjects({ ...objects, nodes: [node('n1', 'z'), node('n2', 'z'), node('n3', 'z')] })), 'replicas-one-zone'), undefined);
  // Existing spread constraints are never replaced by the patch.
  const constrained = deployment('api', { pod: goodPod({ topologySpreadConstraints: [{ maxSkew: 1, topologyKey: 'topology.kubernetes.io/zone', whenUnsatisfiable: 'DoNotSchedule', labelSelector: { matchLabels: { app: 'api' } } }] }) });
  assert.equal(findingOf(analyze(baseObjects({ ...objects, deployments: [constrained] })), 'replicas-one-node').patch, undefined);
  // StatefulSet pods are owned directly.
  const sts = { metadata: { name: 'db', namespace: 'shop' }, spec: { replicas: 3, selector: { matchLabels: { app: 'db' } }, template: { metadata: { labels: { app: 'db' } }, spec: goodPod() } } };
  const stsPod = i => ({ metadata: { name: `db-${i}`, namespace: 'shop', labels: { app: 'db' }, ownerReferences: [{ kind: 'StatefulSet', name: 'db', controller: true }] }, spec: { nodeName: 'n2' }, status: { conditions: [{ type: 'Ready', status: 'True' }] } });
  assert.equal(findingOf(analyze(baseObjects({ nodes, statefulsets: [sts], pods: [stsPod(0), stsPod(1), stsPod(2)] })), 'replicas-one-node').detail, '3 ready replicas on n2');

  // Spot: only on production, only when every ready replica is on spot capacity, for each provider's label.
  const spotNodes = [node('s1', 'a', { 'cloud.google.com/gke-spot': 'true' }), node('s2', 'b', { 'karpenter.sh/capacity-type': 'spot' }), node('r1', 'a')];
  const spotObjects = baseObjects({ nodes: spotNodes, deployments: [deployment('api'), deployment('web')], pods: [rsPod('api', 'a', 's1'), rsPod('api', 'b', 's2'), rsPod('web', 'a', 's1'), rsPod('web', 'b', 'r1')] });
  assert.equal(findingOf(analyze(spotObjects), 'replicas-all-spot'), undefined, 'not production');
  const prod = analyze(spotObjects, { production: true });
  assert.deepEqual(prod.findings.filter(f => f.rule === 'replicas-all-spot').map(f => f.name), ['api']);
  assert.equal(findingOf(prod, 'replicas-all-spot').detail, '2 ready replicas on nodes labelled cloud.google.com/gke-spot=true, karpenter.sh/capacity-type=spot');
  for (const [key, value] of [['eks.amazonaws.com/capacityType', 'SPOT'], ['kubernetes.azure.com/scalesetpriority', 'spot'], ['cloud.google.com/gke-preemptible', 'true']]) {
    const one = baseObjects({ nodes: [node('x', 'a', { [key]: value })], deployments: [deployment('api', { replicas: 1 })], pods: [rsPod('api', 'a', 'x')] });
    assert.ok(findingOf(analyze(one, { production: true }), 'replicas-all-spot'), key);
  }
});

test('the memory-limit fix never proposes a limit below the use seen', () => {
  const MI = 1024 * 1024;
  const pod = goodPod({ containers: [
    goodContainer('api', { resources: { requests: { cpu: '100m', memory: '256Mi' } } }), // uses more than its request
    goodContainer('cache', { resources: { requests: { cpu: '100m', memory: '1Gi' } } }), // uses far less
    goodContainer('worker', { resources: { requests: { cpu: '100m', memory: '128Mi' } } }), // no samples
  ] });
  const seen = new Map([['api', { memory: 700 * MI, since: 0, until: 20 * 60_000 }], ['cache', { memory: 100 * MI, since: 0, until: 20 * 60_000 }]]);
  const asked = [];
  const memoryUsage = s => { asked.push(`${s.kind}/${s.name}`); return seen; };
  const result = analyze(baseObjects({ deployments: [deployment('shop', { pod })], poddisruptionbudgets: [pdbFor('shop', { app: 'shop' })] }), { memoryUsage });
  assert.deepEqual(asked, ['Deployment/shop']);
  const limits = findingOf(result, 'memory-limit-missing');
  assert.deepEqual(limits.containers, ['api', 'cache', 'worker']);
  const patched = Object.fromEntries(limits.patch.spec.template.spec.containers.map(c => [c.name, c.resources.limits.memory]));
  // api: 700Mi × 1.5 = 1050Mi, rounded up to 1088Mi, well above the 256Mi request the old fix used.
  assert.deepEqual(patched, { api: '1088Mi', cache: '1Gi' }); // cache: its request is larger than 150Mi; worker is left out
  for (const [name, value] of Object.entries(patched)) assert.ok(parseMemory(value) >= seen.get(name).memory * 1.5, `${name} ${value}`);
  assert.match(limits.fix, /api: highest use 700 MiB over 20m \(metrics-server, since Rubban opened the cluster\) → 1088Mi/);
  assert.match(limits.fix, /cache: highest use 100 MiB over 20m \(metrics-server, since Rubban opened the cluster\), request 1Gi → 1Gi/);
  assert.match(limits.fix, /can miss the busiest time/);
  assert.match(limits.fix, /No memory usage is known for worker, so the patch leaves it out/);
  // The rule's own text (Advisor's "How to fix") states the method, not numbers.
  assert.match(RULES.find(r => r.id === 'memory-limit-missing').fix, /1\.5 × the highest use seen \(over 7 days from Prometheus.*\), or the memory request when that is larger/);
  // A bare pod cannot be patched: no plan, no usage lookup needed.
  asked.length = 0;
  const bare = analyze(baseObjects({ pods: [{ metadata: { name: 'solo', namespace: 'shop' }, spec: pod, status: { phase: 'Running' } }] }), { memoryUsage });
  assert.equal(findingOf(bare, 'memory-limit-missing').patch, undefined);
  assert.deepEqual(asked, []);
});

test('memoryLimitPlan', () => {
  const MI = 1024 * 1024;
  const plan = memoryLimitPlan([{ name: 'a', resources: {} }, { name: 'b', resources: { requests: { memory: '64Mi' } } }], new Map([['a', { memory: 10 * MI, since: 5, until: 5 }], ['b', { memory: 0 }]]));
  assert.deepEqual([...plan.limits], [['a', '32Mi']]); // 15Mi rounds up to the 32Mi floor
  assert.match(plan.fix, /a: highest use 10 MiB \(metrics-server, since Rubban opened the cluster\) → 32Mi/); // no window when only one sample time is known
  assert.match(plan.fix, /No memory usage is known for b/); // a zero sample is not a measurement
  assert.deepEqual([...memoryLimitPlan([{ name: 'a' }], null).limits], []);
});

test('the liveness fix only probes a port the readiness probe already proves', () => {
  const pod = goodPod({ containers: [
    goodContainer('web', { livenessProbe: undefined, readinessProbe: { httpGet: { path: '/ready', port: 'http' } } }),
    goodContainer('slow', { livenessProbe: undefined, readinessProbe: { tcpSocket: { port: 9000 } }, startupProbe: { tcpSocket: { port: 9000 }, failureThreshold: 60 } }),
    goodContainer('guess', { livenessProbe: undefined, readinessProbe: { exec: { command: ['true'] } }, ports: [{ containerPort: 8080 }] }),
  ] });
  const finding = findingOf(analyze(baseObjects({ deployments: [deployment('shop', { pod })], poddisruptionbudgets: [pdbFor('shop', { app: 'shop' })] })), 'liveness-missing');
  assert.deepEqual(finding.containers, ['web', 'slow', 'guess']);
  assert.deepEqual(finding.patch.spec.template.spec.containers, [
    { name: 'web', livenessProbe: { tcpSocket: { port: 'http' }, periodSeconds: 20, failureThreshold: 3 }, startupProbe: { tcpSocket: { port: 'http' }, periodSeconds: 10, failureThreshold: 30 } },
    { name: 'slow', livenessProbe: { tcpSocket: { port: 9000 }, periodSeconds: 20, failureThreshold: 3 } }, // its own startup probe is kept
  ]); // guess: the declared 8080 is not known to answer, so no liveness probe is guessed for it
  assert.match(finding.fix, /web: http, slow: 9000/);
  assert.match(finding.fix, /guess has no TCP or HTTP readiness probe/);
  // Nothing proven at all: no patch.
  const only = goodPod({ containers: [goodContainer('guess', { livenessProbe: undefined, readinessProbe: undefined, ports: [{ containerPort: 8080 }] })] });
  assert.equal(findingOf(analyze(baseObjects({ deployments: [deployment('one', { pod: only })] })), 'liveness-missing').patch, undefined);
});

test('the memory-limit fix names Prometheus when its 7-day peak is the number used', () => {
  const MI = 1024 * 1024;
  const plan = memoryLimitPlan([{ name: 'app', resources: { requests: { memory: '128Mi' } } }], new Map([['app', { memory: 400 * MI, source: 'prometheus', days: 7 }]]));
  assert.deepEqual([...plan.limits], [['app', '640Mi']]);
  assert.match(plan.fix, /app: highest use 400 MiB over 7 days \(Prometheus\) → 640Mi/);
  assert.doesNotMatch(plan.fix, /can miss the busiest time/); // a week of history is not a short window
});

// D-021: the API server refuses any change to a Job's pod template, so no finding on a Job proposes
// one; a change to the Job itself (ttlSecondsAfterFinished) still has its patch.
test('a Job gets no pod template patch, which the API server would refuse', () => {
  const job = { metadata: { name: 'once', namespace: 'shop' }, spec: { template: { spec: { containers: [{ name: 'x', image: 'x:1', securityContext: { privileged: true } }] } } } };
  const result = analyze(baseObjects({ jobs: [job] }));
  assert.ok(result.findings.length > 1);
  for (const finding of result.findings) {
    if (finding.patch) assert.equal(finding.patch.spec?.template, undefined, `${finding.rule} patches the pod template`);
  }
  assert.deepEqual(findingOf(result, 'job-ttl-missing')?.patch, { spec: { ttlSecondsAfterFinished: 86400 } });
});
