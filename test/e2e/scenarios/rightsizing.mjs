// Rightsizing › Apply… on a Deployment that moved since its last kubectl apply, as a pipeline's
// `kubectl set image` and an autoscaler leave it: the review shows, and Apply changes, the CPU and
// memory the dialog lists and nothing else.
import { sleep } from '../cdp.mjs';

const NAME = 'app-3'; const NAMESPACE = 'ns-00';

async function apply(page, { apiUrl }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[rightsizing] ${text}`);
  const path = `${apiUrl}/apis/apps/v1/namespaces/${NAMESPACE}/deployments/${NAME}`;
  const read = async () => (await fetch(path)).json();
  const container = object => object.spec.template.spec.containers[0];

  // What was applied once, then another image and more replicas by other means.
  const { spec } = await read();
  const applied = { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: NAME, namespace: NAMESPACE }, spec: { replicas: 2, selector: spec.selector, template: spec.template } };
  const moved = { metadata: { annotations: { 'kubectl.kubernetes.io/last-applied-configuration': JSON.stringify(applied) } }, spec: { replicas: 5, template: { spec: { containers: [{ ...container({ spec }), image: `registry.example/${NAME}:9.9.9` }] } } } };
  const patched = await fetch(path, { method: 'PATCH', headers: { 'Content-Type': 'application/merge-patch+json' }, body: JSON.stringify(moved) });
  if (!patched.ok) { fail(`the fake API server refused the setup: HTTP ${patched.status}`); return { failures, done }; }
  const before = await read();

  await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', 'Rightsizing'); await sleep(500); await page.press('Enter');
  const button = `[...document.querySelectorAll('.rs-row')].find(row => row.querySelector('.rs-name-col').title === 'Deployment ${NAMESPACE}/${NAME}')?.querySelector('.rs-apply:not([disabled])')`;
  try { await page.waitForFunction(`!!${button}`, { timeout: 30000 }); } catch { fail(`no recommendation for ${NAMESPACE}/${NAME} within 30 s`); return { failures, done }; }
  await page.eval(`${button}.click()`);
  try { await page.waitForFunction(`/^Apply \\d+ change/.test([...document.querySelectorAll('dialog[open] .review .form-actions button')].at(-1)?.textContent || '')`, { timeout: 20000 }); } catch { fail(`the review did not enable Apply: "${await page.text('dialog[open] .review-result')}"`); return { failures, done }; }
  const changed = await page.eval(`[...document.querySelectorAll('dialog[open] .diff-add, dialog[open] .diff-del')].map(line => line.textContent.trim())`);
  const extra = changed.filter(line => !/^[-+]\s*(cpu|memory|generation): /.test(line));
  if (!changed.length) fail('the review shows no changed line');
  else if (extra.length) fail(`the review changes more than the resources: ${extra.join(' | ').slice(0, 300)}`);
  else done.push('the review changes the resources only');

  await page.eval(`[...document.querySelectorAll('dialog[open] .review .form-actions button')].at(-1).click()`);
  let after = before;
  for (let i = 0; i < 20 && JSON.stringify(container(after).resources) === JSON.stringify(container(before).resources); i++) { await sleep(500); after = await read(); }
  if (JSON.stringify(container(after).resources) === JSON.stringify(container(before).resources)) fail('Apply changed no resources');
  const rest = object => { const copy = structuredClone(object.spec); delete copy.template.spec.containers[0].resources; return JSON.stringify(copy); };
  if (rest(after) !== rest(before)) fail(`Apply changed more than the resources: image ${container(before).image} -> ${container(after).image}, replicas ${before.spec.replicas} -> ${after.spec.replicas}`);
  else done.push('Apply kept the image and the replicas');
  return { failures, done };
}

export const scenarios = [{ name: 'rightsizing', run: apply }];
