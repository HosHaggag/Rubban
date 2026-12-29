// The details panel by itself, on objects the page behind it does not list: an object that does not exist
// is called missing whatever its name is, Try again asks for that object again, and the details follow
// their object: what is done from them, what others change, and its deletion.
import { drive, cluster } from '../drive.mjs';

async function run(page, { apiUrl }) {
  const failures = []; const done = [];
  const ui = drive(page); const api = cluster(apiUrl);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[details] ${label}: ${error.message}`); } }
  async function expect(what, read, ok, options) { const seen = await ui.until(read, ok, options); if (!ok(seen)) throw new Error(`${what}: ${JSON.stringify(seen)}`); }
  const error = () => page.eval(`document.querySelector('#drawer-content .error-state h2')?.textContent || ''`);
  const follow = name => ui.click('#drawer-content a.link', name);

  // A pod whose ConfigMap and Secret do not exist, both named like another failure.
  const pods = '/api/v1/namespaces/default/pods'; const maps = '/api/v1/namespaces/default/configmaps';
  await api.create(pods, { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'e2e-edge', namespace: 'default' }, status: { phase: 'Pending' }, spec: { containers: [{ name: 'edge', image: 'edge:1' }], volumes: [{ name: 'tls', secret: { secretName: 'e2e-wildcard-certificate' } }, { name: 'settings', configMap: { name: 'e2e-timeout-settings' } }] } });
  await ui.openDetails('Pods', 'e2e-edge');
  await check('a missing Secret named after a certificate is missing, not untrusted', async () => { await follow('e2e-wildcard-certificate'); await expect('the details say', error, text => text === 'Not found'); });
  await check('Try again in the details opens the object once it exists', async () => {
    await page.click('#drawer-back'); await ui.drawerShows('e2e-edge');
    await follow('e2e-timeout-settings'); await expect('the details say', error, text => text === 'Not found');
    await api.create(maps, { apiVersion: 'v1', kind: 'ConfigMap', metadata: { name: 'e2e-timeout-settings', namespace: 'default' }, data: { READ_TIMEOUT: '30s' } });
    await ui.click('#drawer-content .error-state button', 'Try again');
    await expect('the details show', () => page.eval(`document.querySelector('#drawer-content .data-row textarea')?.value || document.querySelector('#drawer-content')?.innerText.slice(0, 120)`), text => text === '30s');
  });

  const notice = () => page.eval(`document.querySelector('#drawer-content .live-notice')?.textContent || ''`);
  await check('a ConfigMap opened from a pod says that somebody else changed it', async () => { await api.patch(`${maps}/e2e-timeout-settings`, { data: { READ_TIMEOUT: '60s' } }); await expect('the notice', notice, text => /^Changed in the cluster/.test(text)); });
  await check('and that it was deleted', async () => { await api.remove(`${maps}/e2e-timeout-settings`); await expect('the notice', notice, text => /deleted from the cluster/.test(text)); });

  // From a pod up to its Deployment, which the Pods list behind does not have.
  const apps = '/apis/apps/v1/namespaces/ns-02'; const [pod] = (await api.get('/api/v1/namespaces/ns-02/pods')).items.filter(item => item.metadata.ownerReferences?.[0]?.kind === 'ReplicaSet');
  const set = pod.metadata.ownerReferences[0].name; const deployment = (await api.get(`${apps}/replicasets/${set}`)).metadata.ownerReferences[0].name;
  const actions = () => page.eval(`[...document.querySelectorAll('#drawer-content .detail-actions button')].map(node => node.textContent.trim()).join(' | ')`);
  const replicas = () => page.eval(`[...document.querySelectorAll('#drawer-content dt')].find(node => node.textContent === 'Replicas')?.nextElementSibling.textContent || ''`);
  await check('a Deployment opened by links shows what was done from its details', async () => {
    await ui.openDetails('Pods', pod.metadata.name);
    await follow(set); await ui.drawerShows(set); await follow(deployment); await ui.drawerShows(deployment);
    await ui.click('#drawer-content .detail-actions button', /Pause rollout$/);
    await expect('its actions', actions, text => /Resume rollout/.test(text));
  });
  await check('and what somebody else did', async () => { await api.patch(`${apps}/deployments/${deployment}`, { spec: { replicas: 3 } }); await expect('its Replicas', replicas, text => /^3 desired/.test(text)); });

  await api.patch(`${apps}/deployments/${deployment}`, { spec: { replicas: 1, paused: null } });
  await Promise.all([api.remove(`${pods}/e2e-edge`), api.remove(`${maps}/e2e-timeout-settings`)].map(gone => gone.catch(() => {})));
  return { failures, done };
}

export const scenarios = [{ name: 'details', run }];
