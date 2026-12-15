// Prometheus history, against the fake server's Prometheus (`-prometheus`): the Metrics & monitoring
// page finds it and draws CPU, memory and pods for 1 hour and 7 days, a pod's Metrics tab draws its
// CPU and memory from it, and Rightsizing reads its 7-day history: the source line, and a container's
// p95 CPU equal to what the fake's Prometheus answers for it. Every query must go through the API
// server's service proxy.
import { sleep } from './cdp.mjs';

const PROXY = '/api/v1/namespaces/monitoring/services/http:prometheus-operated:9090/proxy/api/v1/';
const flat = s => (s || '').replace(/\s+/g, ' ').trim();

export async function smokePrometheus(page, { apiUrl, namespace = 'ns-02', app = 'app-22' } = {}) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[prometheus] ${text}`);
  const seq = async () => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=999999999`)).json()).next;
  const since = async n => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=${n}`)).json()).items || [];
  const open = async label => {
    await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', label); await sleep(500); await page.press('Enter');
  };
  const waitText = async (selector, re, seconds) => {
    for (let i = 0; i < seconds * 2; i++) { const text = flat(await page.eval(`document.querySelector(${JSON.stringify(selector)})?.innerText || ''`)); if (re.test(text)) return text; await sleep(500); }
    return null;
  };
  page.clearProblems();

  // The Metrics & monitoring page.
  const n0 = await seq();
  await open('Metrics & monitoring');
  const metrics = await waitText('#main', /Prometheus · monitoring\/prometheus-operated:9090[\s\S]*Usage · [\d.]+ cores[\s\S]*Usage · [\d.]+ [KMGT]iB[\s\S]*Pods · \d+/, 20);
  if (!metrics) fail(`the Metrics page did not draw CPU, memory and pods from Prometheus within 20 s: "${flat(await page.eval(`document.querySelector('#main')?.innerText`)).slice(0, 300)}"`);
  else {
    if (/No samples/.test(metrics)) fail('the Metrics page says "No samples" for a series the fake serves');
    done.push('metrics page, 1 hour');
    const picked = await page.eval(`(() => { const s = [...document.querySelectorAll('#main select')].find(s => [...s.options].some(o => o.value === '7d')); if (!s) return false; s.value = '7d'; s.dispatchEvent(new Event('change', { bubbles: true })); return true; })()`);
    if (!picked) fail('no 7 days range on the Metrics page');
    else {
      await sleep(3000);
      const week = flat(await page.eval(`document.querySelector('#main').innerText`));
      if (!/Dec|Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov/.test(week) || /No samples/.test(week)) fail(`7 days: no dated axis or "No samples": "${week.slice(0, 300)}"`);
      else done.push('metrics page, 7 days');
    }
  }
  const proxied = (await since(n0)).filter(r => r.path.includes('/query_range?'));
  if (!proxied.length) fail('no query_range reached the fake server');
  else if (proxied.some(r => !r.path.startsWith(PROXY))) fail(`a Prometheus query did not go through the service proxy: ${proxied.find(r => !r.path.startsWith(PROXY)).path.slice(0, 120)}`);

  // A pod's Metrics tab.
  await open('Pods'); await sleep(2000);
  await page.type('#main input.table-search', `${app}-`, { clear: true }); await sleep(1000);
  const row = await page.eval(`(() => { const r = [...document.querySelectorAll('#main tbody tr')].find(r => /Running/.test(r.innerText) && r.innerText.includes(${JSON.stringify(app + '-')}) && r.innerText.includes(${JSON.stringify(namespace)})); if (!r) return ''; r.setAttribute('data-e2e', 'pod'); return r.innerText; })()`);
  if (!row) fail(`no running ${namespace}/${app} pod in the Pods view`);
  else {
    await page.click('[data-e2e="pod"]'); await sleep(1500);
    const tab = await page.eval(`(() => { const t = [...document.querySelectorAll('#drawer [role=tab], #drawer button')].find(b => b.innerText.trim() === 'Metrics'); if (!t) return false; t.setAttribute('data-e2e', 'metrics-tab'); return true; })()`);
    if (!tab) fail('the pod drawer has no Metrics tab');
    else {
      await page.click('[data-e2e="metrics-tab"]');
      const pod = await waitText('#drawer', /Prometheus · monitoring\/prometheus-operated:9090[\s\S]*Usage · [\d.]+m?[\s\S]*Working set · [\d.]+ [KMG]iB/, 15);
      if (!pod) fail(`the pod's Metrics tab did not draw CPU and memory from Prometheus: "${flat(await page.eval(`document.querySelector('#drawer')?.innerText`)).slice(0, 300)}"`);
      else done.push('pod metrics tab');
    }
    await page.press('Escape'); await sleep(500);
  }

  // Rightsizing's 7-day history.
  await open('Rightsizing');
  const source = await waitText('#main', /Prometheus monitoring\/prometheus-operated:9090 · p95 CPU and peak memory per container over 7 days · data covers 9d/, 30);
  if (!source) fail(`Rightsizing does not name Prometheus as its 7-day source: "${flat(await page.eval(`document.querySelector('#main')?.innerText`)).slice(0, 400)}"`);
  else {
    const q = `max by (namespace, pod, container) (quantile_over_time(0.95, rate(container_cpu_usage_seconds_total{container!="",container!="POD",namespace="${namespace}"}[5m])[7d:5m]))`;
    const answer = await (await fetch(`${apiUrl}${PROXY}query?query=${encodeURIComponent(q)}`)).json();
    const sample = answer.data.result.find(r => r.metric.pod.startsWith(`${app}-`) && r.metric.container === app);
    const expected = `${Math.round(Number(sample?.value?.[1]) * 1000)}m p95`;
    await page.type('#main input[placeholder^="Filter workloads"]', `${namespace}/${app}`, { clear: true }); await sleep(800);
    await page.eval(`(() => { const r = [...document.querySelectorAll('#main tbody tr')].find(r => r.innerText.includes(${JSON.stringify(`${namespace}/${app}`)})); (r?.querySelector('button, .expander, td') || r)?.click(); })()`);
    const detail = await waitText('#main', /Usage source: Prometheus, 7 days/, 5);
    if (!detail) fail(`the expanded ${namespace}/${app} row does not say its usage comes from Prometheus`);
    else if (!detail.includes(expected)) fail(`${namespace}/${app}: expected "${expected}" (the fake's p95), the row says "${(detail.match(/Usage source[\s\S]{0,200}/) || [''])[0]}"`);
    else done.push(`rightsizing history (${expected})`);
  }
  for (const p of page.problems().exceptions) fail(`exception ${p.text.split('\n')[0]}`);
  for (const p of page.problems().console) fail(`console error ${p.text.split('\n')[0]}`);
  for (const p of page.problems().failed) fail(`failed request ${p.method} ${p.url} ${p.status || p.error}`);
  return { failures, done };
}
