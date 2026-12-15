// A port forward whose context is rewritten to point at another API server (T-036): it keeps running
// and is marked; when its connection drops it must not heal onto the new server by itself. It goes to
// an error that says so, the local port stays closed, and the new server receives no port-forward.
// Run in the two-cluster phase: prod's kubeconfig is pointed at staging's server, then restored.
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { sleep } from './cdp.mjs';

const freePort = () => new Promise((resolve, reject) => { const s = createServer(); s.unref(); s.on('error', reject); s.listen(0, '127.0.0.1', () => { const { port } = s.address(); s.close(() => resolve(port)); }); });

export async function smokeMovedForward({ url, token, apiUrls, kubeconfigs, namespace = 'ns-01', pod = 'app-1-7c66c444db-00001' }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[moved forward] ${text}`);
  const call = async (path, opts = {}) => (await fetch(url.replace(/\/$/, '') + path, { ...opts, headers: { 'X-Rubban-Token': token, 'Content-Type': 'application/json' } })).json();
  const through = async port => { try { return (await (await fetch(`http://127.0.0.1:${port}/moved`)).text()).trim(); } catch { return null; } };
  const forwardRequests = async (api, after) => ((await (await fetch(`${api}/_fakeapi/requests?after=${after}`)).json()).items || []).filter(r => r.path.includes('/portforward'));
  const seq = async api => (await (await fetch(`${api}/_fakeapi/requests?after=999999999`)).json()).next;
  const original = readFileSync(kubeconfigs.prod, 'utf8');
  const localPort = await freePort();
  const created = await call('/api/forwards', { method: 'POST', body: JSON.stringify({ context: 'prod', namespace, resource: 'pods', name: pod, localPort, remotePort: 8080 }) });
  const get = async () => (await call('/api/forwards')).items?.find(f => f.id === created.id);
  try {
    if (!created.id) { fail(`could not create a forward: ${JSON.stringify(created).slice(0, 160)}`); return { failures, done }; }
    let f; for (let i = 0; i < 20; i++) { await sleep(500); f = await get(); if (f?.status === 'ready') break; }
    if (f?.status !== 'ready' || !(await through(localPort))) { fail(`the forward on prod is not ready: ${f?.status} ${f?.lastError || ''}`); return { failures, done }; }
    writeFileSync(kubeconfigs.prod, original.replace(apiUrls.prod, apiUrls.staging));
    for (let i = 0; i < 40; i++) { await sleep(500); f = await get(); if (f?.serverChanged) break; }
    if (!f?.serverChanged) { fail('the forward is not marked within 20 s of prod pointing at another server'); return { failures, done }; }
    if (f.status !== 'ready' || !(await through(localPort))) fail(`a marked forward should keep running on the cluster it was opened on: ${f.status}`);
    done.push('marked, still running');
    const n = await seq(apiUrls.staging);
    await fetch(`${apiUrls.prod}/_fakeapi/faults?sessions=1`, { method: 'POST' });
    await sleep(6000);
    f = await get();
    if (f?.status !== 'error' || !/another cluster/.test(f?.lastError || f?.error || '')) fail(`after the drop the forward is "${f?.status}" (${f?.lastError || f?.error || 'no error'}), not an error saying prod points at another cluster`);
    if (await through(localPort)) fail(`local port ${localPort} still answers after the drop`);
    const leaked = await forwardRequests(apiUrls.staging, n);
    if (leaked.length) fail(`the forward healed onto the new server: ${leaked.map(r => `${r.method} ${r.path.split('?')[0]}`).join(', ')}`);
    if (!failures.length) done.push('not restarted onto the new server');
  } finally {
    writeFileSync(kubeconfigs.prod, original);
    if (created.id) await call(`/api/forwards/${created.id}`, { method: 'DELETE' }).catch(() => {});
  }
  return { failures, done };
}
