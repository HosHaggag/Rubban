// The details panel by itself, on objects the page behind it does not list: an object that does not exist
// is called missing whatever its name is, and Try again asks for that object again.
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

  await Promise.all([api.remove(`${pods}/e2e-edge`), api.remove(`${maps}/e2e-timeout-settings`)].map(gone => gone.catch(() => {})));
  return { failures, done };
}

export const scenarios = [{ name: 'details', run }];
