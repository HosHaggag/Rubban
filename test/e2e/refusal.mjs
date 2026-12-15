// The stack must refuse to run when Rubban sees any context besides the fake ones. This adds a
// kubeconfig with a second context that looks like a real production cluster (an HTTPS server and
// a gke-gcloud-auth-plugin credential plugin) and expects startStack to stop with "Refusing to run"
// before a browser opens. The server is a local listener that counts connections and the plugin a
// script that leaves a mark when it runs: both must stay untouched, because the refusal has to
// happen before anything talks to the other cluster.
import { mkdtempSync, writeFileSync, rmSync, existsSync, chmodSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { startStack } from './stack.mjs';

export const REAL_LOOKING = 'gke_payments-prod_europe-west1_payments';

export async function checkRefusal() {
  const dir = mkdtempSync(join(tmpdir(), 'rubban-e2e-refusal-'));
  let connections = 0;
  const listener = createServer(socket => { connections++; socket.destroy(); });
  await new Promise(ok => listener.listen(0, '127.0.0.1', ok));
  const port = listener.address().port;
  const mark = join(dir, 'plugin-ran');
  const plugin = join(dir, 'gke-gcloud-auth-plugin');
  writeFileSync(plugin, `#!/bin/sh\ntouch '${mark}'\nexit 1\n`);
  chmodSync(plugin, 0o755);
  const extra = join(dir, 'other.kubeconfig');
  writeFileSync(extra, [
    'apiVersion: v1', 'kind: Config', `current-context: ${REAL_LOOKING}`,
    'clusters:', `- name: ${REAL_LOOKING}`, '  cluster:', `    server: https://127.0.0.1:${port}`, '    insecure-skip-tls-verify: true',
    'contexts:', `- name: ${REAL_LOOKING}`, '  context:', `    cluster: ${REAL_LOOKING}`, `    user: ${REAL_LOOKING}`,
    'users:', `- name: ${REAL_LOOKING}`, '  user:', '    exec:', '      apiVersion: client.authentication.k8s.io/v1beta1', `      command: ${plugin}`, '      interactiveMode: Never', '',
  ].join('\n'));
  try {
    const stack = await startStack({ extraKubeconfig: extra });
    stack.stop();
    return 'the stack started although a second context was visible';
  } catch (error) {
    const problems = [];
    if (!error.message.includes(`Refusing to run: Rubban sees contexts ["fakeapi","${REAL_LOOKING}"]`)) problems.push(`unexpected error: ${error.message.split('\n')[0]}`);
    if (connections) problems.push(`${connections} connection(s) reached the other cluster's server before the refusal`);
    if (existsSync(mark)) problems.push('the other cluster\'s credential plugin ran before the refusal');
    return problems.join('; ');
  } finally {
    listener.close();
    rmSync(dir, { recursive: true, force: true });
  }
}
