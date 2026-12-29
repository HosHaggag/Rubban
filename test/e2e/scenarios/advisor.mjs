// Advisor › Fix… on a Deployment that a pipeline applies from a manifest without a replica count, which
// an autoscaler holds at six: Fix… changes what the finding names, kubectl's record of the last apply
// stays the pipeline's, and so its next apply leaves the six replicas alone.
import { execFileSync } from 'node:child_process';
import { drive } from '../drive.mjs';

const NAME = 'scaled-api'; const NAMESPACE = 'ns-00';
const APPLY = 'dialog[open] .review .form-actions button';

async function fix(page, { apiUrl, kubeconfigs }) {
  const failures = []; const done = [];
  const check = (ok, name, problem) => { if (ok) done.push(name); else failures.push(`[advisor] ${problem}`); };
  const { openView, click, until } = drive(page);
  const read = async () => (await fetch(`${apiUrl}/apis/apps/v1/namespaces/${NAMESPACE}/deployments/${NAME}`)).json();
  const recorded = object => object.metadata.annotations['kubectl.kubernetes.io/last-applied-configuration'];
  const probe = object => object.spec.template.spec.containers[0].readinessProbe;
  const kubectl = (...args) => execFileSync('kubectl', ['--kubeconfig', kubeconfigs.fakeapi, '--namespace', NAMESPACE, ...args], { input: JSON.stringify(manifest), encoding: 'utf8' });

  const container = { name: 'app', image: 'registry.example/api:1.4.2', ports: [{ containerPort: 8080 }] };
  const manifest = { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: NAME }, spec: { selector: { matchLabels: { app: NAME } }, template: { metadata: { labels: { app: NAME } }, spec: { containers: [container] } } } };
  kubectl('apply', '--validate=false', '--filename=-');
  kubectl('scale', 'deployment', NAME, '--replicas=6');
  const before = await read();

  await openView('Advisor');
  await page.waitFor('.advisor-search', { timeout: 30000 });
  await page.type('.advisor-search', `${NAME} readiness-missing`, { clear: true });
  await click('.advisor-row button', 'Fix…', { timeout: 30000 });
  await click(APPLY, /^Apply 1 change$/, { timeout: 20000 });
  const changed = await page.eval(`[...document.querySelectorAll('dialog[open] .diff-add, dialog[open] .diff-del')].map(line => line.textContent.trim())`);
  const after = await until(read, object => probe(object));
  check(probe(after)?.tcpSocket?.port === 8080, 'Apply sets the probe', `Apply set no readiness probe; the review showed ${changed.join(' | ').slice(0, 300) || 'no change'}`);
  check(recorded(after) === recorded(before) && after.spec.replicas === 6, 'the record of the last apply is untouched', 'Apply rewrote what kubectl recorded as last applied');

  // The team puts the probe in its manifest, as the dialog says, and the pipeline applies it.
  container.readinessProbe = { tcpSocket: { port: 8080 }, periodSeconds: 10 };
  kubectl('apply', '--validate=false', '--filename=-');
  const { spec } = await read();
  check(spec.replicas === 6, 'the next apply keeps the six replicas', `the next apply of the manifest reset the replicas: 6 -> ${spec.replicas ?? 'unset, which Kubernetes makes 1'}`);
  kubectl('delete', 'deployment', NAME, '--wait=false');
  return { failures, done };
}

export const scenarios = [{ name: 'advisor', run: fix }];
