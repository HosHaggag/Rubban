// Starts the fake API server (with the incidents scenario) and `rubban web` on free loopback ports,
// isolated from the machine's clusters: KUBECONFIG points at the kubeconfig the fake server writes,
// HOME and RUBBAN_DATA_DIR at a temporary folder, updates and the login-shell environment are off.
// It refuses to go on if Rubban sees any context but `fakeapi`, and stop() ends everything it started.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, rmSync, mkdirSync, readFileSync, existsSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, dirname, resolve, delimiter } from 'node:path';
import { fileURLToPath } from 'node:url';
import { sleep } from './cdp.mjs';

const REPO = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..');
const EXE = process.platform === 'win32' ? '.exe' : '';

// A free loopback port. RUBBAN_E2E_PORT_BASE=N takes N, N+1, … instead of any free port, for
// machines where tests must stay inside a range; one that is taken (another program's connection may
// have it for a minute) is skipped.
let nextPort = Number(process.env.RUBBAN_E2E_PORT_BASE) || 0;
const lastPort = nextPort + 40;
export function freePort() {
  const wanted = nextPort ? nextPort++ : 0;
  return new Promise((ok, fail) => {
    const server = createServer();
    server.once('error', error => { if (error.code === 'EADDRINUSE' && wanted && nextPort < lastPort) freePort().then(ok, fail); else fail(error); });
    server.listen(wanted, '127.0.0.1', () => { const { port } = server.address(); server.close(() => ok(port)); });
  });
}

function killTree(child) {
  if (!child || child.exitCode !== null) return;
  try {
    if (process.platform === 'win32') execFileSync('taskkill', ['/T', '/F', '/PID', String(child.pid)], { stdio: 'ignore' });
    else process.kill(-child.pid, 'SIGTERM'); // the process group: rubban's kubectl proxies go too
  } catch { try { child.kill('SIGKILL'); } catch { /* gone */ } }
}

async function waitFor(what, test, timeoutMs, logs) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const value = await test().catch(() => null);
    if (value) return value;
    if (Date.now() > deadline) throw new Error(`${what} did not happen within ${timeoutMs / 1000} s.\n${logs()}`);
    await sleep(200);
  }
}

// extraKubeconfig (tests of the refusal only): one more kubeconfig in the list.
// clusters: one fake API server per entry, each with its own context name and extra flags; the
// default is the single `fakeapi` cluster with the incidents scenario, Helm and Argo CD, Prometheus, and
// the add-ons and their consoles.
// addons: the sidebar of every cluster has each add-on that is found in it, so that their views are
// among the ones the phases open. false: as a new user finds it.
export async function startStack({ pods = 300, namespaces = 8, churn = 5, clusters = [{ name: 'fakeapi', flags: ['-incidents', '-gitops', '-prometheus', '-addons'] }], extraKubeconfig = '', addons = true } = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'rubban-e2e-'));
  const home = join(dir, 'home'); const data = join(dir, 'data');
  mkdirSync(home); mkdirSync(data);
  const kubeconfigs = clusters.map(c => join(dir, `${c.name}.kubeconfig`));
  const children = [];
  const out = { fakeapi: '', rubban: '' };
  const logs = () => `--- fake API servers ---\n${out.fakeapi.slice(-2000)}\n--- rubban ---\n${out.rubban.slice(-2000)}`;
  const env = {
    ...process.env,
    KUBECONFIG: [...kubeconfigs, ...(extraKubeconfig ? [extraKubeconfig] : [])].join(delimiter), HOME: home, USERPROFILE: home, RUBBAN_DATA_DIR: data,
    RUBBAN_SKIP_SHELL_ENV: '1', RUBBAN_DISABLE_UPDATES: '1',
  };
  for (const name of ['CLOUDSDK_CONFIG', 'GOOGLE_APPLICATION_CREDENTIALS', 'AWS_PROFILE', 'AZURE_CONFIG_DIR']) delete env[name];
  const stop = () => { for (const child of children.reverse()) killTree(child); try { rmSync(dir, { recursive: true, force: true, maxRetries: 5 }); } catch { /* best effort */ } };
  try {
    const fakeBin = join(dir, 'fakeapi' + EXE); const rubbanBin = join(dir, 'rubban' + EXE);
    // Built with the caller's Go environment (module cache, toolchain); only the run gets the isolated one.
    execFileSync('go', ['build', '-o', fakeBin, './cmd/fakeapi'], { cwd: REPO, stdio: 'inherit' });
    execFileSync('go', ['build', '-o', rubbanBin, './cmd/rubban'], { cwd: REPO, stdio: 'inherit' });
    const apiUrls = {};
    for (const [i, cluster] of clusters.entries()) {
      const apiPort = await freePort();
      apiUrls[cluster.name] = `http://127.0.0.1:${apiPort}`;
      const fake = spawn(fakeBin, ['-addr', `127.0.0.1:${apiPort}`, '-pods', String(pods), '-namespaces', String(namespaces), '-churn', String(churn), '-context', cluster.name, ...cluster.flags, '-kubeconfig', kubeconfigs[i]],
        { env, detached: process.platform !== 'win32', stdio: ['ignore', 'pipe', 'pipe'] });
      children.push(fake);
      fake.stdout.on('data', d => { out.fakeapi += d; }); fake.stderr.on('data', d => { out.fakeapi += d; });
      await waitFor(`the fake API server ${cluster.name} writing its kubeconfig`, async () => existsSync(kubeconfigs[i]), 15000, logs);
    }
    const webPort = await freePort();
    const url = `http://127.0.0.1:${webPort}/`;
    let rubban = null;
    // Starts `rubban web` and answers with the token of this run.
    const startRubban = () => {
      rubban = spawn(rubbanBin, ['web'], { env: { ...env, RUBBAN_PORT: String(webPort) }, detached: process.platform !== 'win32', stdio: ['ignore', 'pipe', 'pipe'] });
      children.push(rubban);
      rubban.stdout.on('data', d => { out.rubban += d; }); rubban.stderr.on('data', d => { out.rubban += d; });
      return waitFor('rubban web starting', async () => {
        const connection = JSON.parse(readFileSync(join(data, 'connection.json'), 'utf8'));
        return connection.port === webPort && connection.pid === rubban.pid ? connection.token : null;
      }, 30000, logs);
    };
    const token = await startRubban();
    const contexts = await waitFor('/api/contexts answering', async () => {
      const res = await fetch(url + 'api/contexts', { headers: { 'X-Rubban-Token': token } });
      return res.ok ? res.json() : null;
    }, 15000, logs);
    const names = (contexts.contexts || []).map(c => c.name).sort();
    const expected = clusters.map(c => c.name).sort();
    if (JSON.stringify(names) !== JSON.stringify(expected)) throw new Error(`Refusing to run: Rubban sees contexts ${JSON.stringify(names)}, expected only ${JSON.stringify(expected)}. Nothing was opened.`);
    // What the page remembers (tabs, columns, filters) lives in the data folder, so the next browser of
    // the run would start where the last one stopped: forget it, for a browser that has to start new.
    const clearUiState = async () => {
      const headers = { 'X-Rubban-Token': stack.token, 'Content-Type': 'application/json' };
      const res = await fetch(url + 'api/ui-state', { headers });
      if (!res.ok) return; // a build that keeps it in the browser only
      const { values = {} } = await res.json();
      const set = Object.fromEntries(Object.keys(values).map(key => [key, null]));
      if (Object.keys(set).length) await fetch(url + 'api/ui-state', { method: 'PUT', headers, body: JSON.stringify({ set }) });
    };
    // Rubban quits and starts again with the same data folder and port. The token is another one, so an
    // open page has to be loaded again.
    const restartRubban = async () => {
      const gone = new Promise(resolve => rubban.once('exit', resolve));
      killTree(rubban);
      await gone;
      stack.token = await startRubban();
    };
    const headers = () => ({ 'X-Rubban-Token': stack.token, 'Content-Type': 'application/json' });
    // What a cluster's sidebar shows of the add-ons ({ added, removed, seen }); null: nothing chosen yet.
    const setAddons = async (context, choice) => {
      const res = await fetch(url + 'api/preferences/merge', { method: 'POST', headers: headers(), body: JSON.stringify({ changes: [{ path: ['addonsByContext', context], value: choice }] }) });
      if (!res.ok) throw new Error(`the add-ons of ${context} could not be chosen: HTTP ${res.status} ${await res.text()}`);
    };
    const findAddons = async context => {
      const res = await fetch(`${url}api/addons?context=${encodeURIComponent(context)}`, { headers: headers() });
      return res.ok ? Object.keys((await res.json()).found) : null;
    };
    const stack = { url, apiUrls, apiUrl: apiUrls[clusters[0].name], token, fakeBin, stop, logs, clearUiState, setAddons, findAddons, restartRubban, kubeconfigs: Object.fromEntries(clusters.map((c, i) => [c.name, kubeconfigs[i]])) };
    if (addons) for (const name of names) await setAddons(name, { added: await waitFor(`the add-ons of ${name}`, () => findAddons(name), 30000, logs) });
    return stack;
  } catch (error) {
    stop();
    throw error;
  }
}
