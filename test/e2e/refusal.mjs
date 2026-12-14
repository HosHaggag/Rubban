// The stack must refuse to run when Rubban sees any context besides the fake ones. This adds a
// kubeconfig with a second context (pointing at a closed loopback port, so nothing is ever
// reached) and expects startStack to stop with "Refusing to run" before a browser opens.
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { startStack } from './stack.mjs';

export async function checkRefusal() {
  const dir = mkdtempSync(join(tmpdir(), 'rubban-e2e-refusal-'));
  const extra = join(dir, 'other.kubeconfig');
  writeFileSync(extra, 'apiVersion: v1\nkind: Config\nclusters:\n- name: not-fake\n  cluster:\n    server: http://127.0.0.1:9\ncontexts:\n- name: not-fake\n  context:\n    cluster: not-fake\n    user: not-fake\nusers:\n- name: not-fake\n  user: {}\n');
  try {
    const stack = await startStack({ extraKubeconfig: extra });
    stack.stop();
    return 'the stack started although a second context was visible';
  } catch (error) {
    return /Refusing to run: Rubban sees contexts \["fakeapi","not-fake"\]/.test(error.message) ? '' : `unexpected error: ${error.message.split('\n')[0]}`;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}
