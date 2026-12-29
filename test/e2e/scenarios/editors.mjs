// The editors in the details (a binding's subjects, the data of a ConfigMap and of a Secret) change
// what the cluster has now, not what it had when the details were opened: several changes in a row
// without closing the details, with somebody else's change in between. Every step is read back from
// the fake API server itself.
import { drive, cluster } from '../drive.mjs';

const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);

async function run(page, { apiUrl }) {
  const failures = []; const done = [];
  const ui = drive(page); const api = cluster(apiUrl);
  // One step: do it, then wait for the cluster to hold exactly `want`.
  async function step(label, act, read, want) {
    try { await act(); } catch (error) { failures.push(`[editors] ${label}: ${error.message}`); return; }
    const got = await ui.until(read, value => same(value, want));
    if (same(got, want)) done.push(label); else failures.push(`[editors] ${label}: ${JSON.stringify(got)} instead of ${JSON.stringify(want)}`);
  }
  const sorted = object => Object.fromEntries(Object.entries(object || {}).sort(([a], [b]) => a.localeCompare(b)));

  // ---- The subjects of a RoleBinding ----
  const bindings = '/apis/rbac.authorization.k8s.io/v1/namespaces/default/rolebindings';
  const user = name => ({ kind: 'User', name, apiGroup: 'rbac.authorization.k8s.io' });
  await api.create(bindings, { apiVersion: 'rbac.authorization.k8s.io/v1', kind: 'RoleBinding', metadata: { name: 'e2e-deployers', namespace: 'default' }, roleRef: { apiGroup: 'rbac.authorization.k8s.io', kind: 'Role', name: 'deployer' }, subjects: [user('alice'), user('mallory')] });
  const subjects = async () => ((await api.get(`${bindings}/e2e-deployers`)).subjects || []).map(subject => subject.name);
  const listed = () => page.eval(`[...document.querySelectorAll('#drawer-content .mini-table tbody tr')].map(row => row.cells[2].textContent)`);
  const pick = name => page.eval(`document.querySelector('#drawer-content input[aria-label="Select ${name}"]').click()`);
  const add = async name => { await page.type('#action-dialog [name=name]', name, { clear: true }); await page.click('#action-dialog button[type=submit]'); };
  await ui.openDetails('Role Bindings', 'e2e-deployers');
  await step('a subject is removed', async () => { await pick('mallory'); await ui.click('#drawer-content button', 'Remove selected'); }, subjects, ['alice']);
  await step('the details list who is left', async () => {}, listed, ['alice']);
  await step('adding one does not bring the removed one back', async () => { await ui.click('#drawer-content button', 'Add subject'); await page.eval(`document.querySelector('#action-dialog [name=kind]').value = 'User'`); await add('bob'); }, subjects, ['alice', 'bob']);
  await step('a second one from the same dialog keeps the first', () => add('carol'), subjects, ['alice', 'bob', 'carol']);
  await page.press('Escape');
  await api.patch(`${bindings}/e2e-deployers`, { subjects: [...(await api.get(`${bindings}/e2e-deployers`)).subjects, user('dave')] });
  await step('a subject somebody else added meanwhile stays', async () => { await pick('alice'); await ui.click('#drawer-content button', 'Remove selected'); }, subjects, ['bob', 'carol', 'dave']);

  // ---- The data of a ConfigMap ----
  const maps = '/api/v1/namespaces/default/configmaps';
  await api.create(maps, { apiVersion: 'v1', kind: 'ConfigMap', metadata: { name: 'e2e-settings', namespace: 'default' }, data: { LOG_LEVEL: 'info', MODE: 'fast' } });
  const data = async () => sorted((await api.get(`${maps}/e2e-settings`)).data);
  const row = key => `[...document.querySelectorAll('#drawer-content .data-row')].find(row => (row.querySelector('.data-key')?.textContent ?? row.querySelector('.data-key-input').value) === ${JSON.stringify(key)})`;
  const editor = () => page.eval(`Object.fromEntries([...document.querySelectorAll('#drawer-content .data-row')].map(row => [row.querySelector('.data-key')?.textContent ?? row.querySelector('.data-key-input').value, row.querySelector('textarea').value]))`).then(sorted);
  // After a save the fields wait until the saved data is drawn again.
  const ready = key => page.waitForFunction(`${row(key)}?.querySelector('textarea')?.readOnly === false`);
  const type = async (key, value) => { await ready(key); await page.eval(`${row(key)}.querySelector('textarea').dataset.now = '1'`); await page.type('[data-now]', value, { clear: true }); await page.eval(`document.querySelector('[data-now]')?.removeAttribute('data-now')`); };
  const removeRow = async key => { await ready(key); await page.eval(`[...${row(key)}.querySelectorAll('button')].find(button => button.textContent === 'Remove').click()`); };
  const addRow = async (key, value) => { await page.waitForFunction(`!![...document.querySelectorAll('#drawer-content .form-actions button:enabled')].find(node => node.textContent === 'Add key')`); await ui.click('#drawer-content button', 'Add key'); await page.eval(`[...document.querySelectorAll('#drawer-content .data-key-input')].at(-1).value = ${JSON.stringify(key)}`); await type(key, value); };
  const save = () => ui.click('#drawer-content button', 'Save changes');
  await ui.openDetails('Config Maps', 'e2e-settings');
  await step('a value is changed', async () => { await type('LOG_LEVEL', 'debug'); await save(); }, data, { LOG_LEVEL: 'debug', MODE: 'fast' });
  await step('the old value typed back is saved too', async () => { await type('LOG_LEVEL', 'info'); await save(); }, data, { LOG_LEVEL: 'info', MODE: 'fast' });
  await step('a key removed and added again keeps the new value', async () => { await removeRow('LOG_LEVEL'); await addRow('LOG_LEVEL', 'warn'); await save(); }, data, { LOG_LEVEL: 'warn', MODE: 'fast' });
  await step('a new key is saved', async () => { await addRow('TEMP_FLAG', 'on'); await save(); }, data, { LOG_LEVEL: 'warn', MODE: 'fast', TEMP_FLAG: 'on' });
  await step('and removed again', async () => { await removeRow('TEMP_FLAG'); await save(); }, data, { LOG_LEVEL: 'warn', MODE: 'fast' });
  await step('the editor shows what was saved after a look at the YAML', async () => { await page.click('#resource-tab-yaml'); await page.waitFor('#drawer-content textarea.editor'); await page.click('#resource-tab-overview'); }, editor, { LOG_LEVEL: 'warn', MODE: 'fast' });

  // ---- The values of a Secret ----
  const secrets = '/api/v1/namespaces/default/secrets';
  await api.create(secrets, { apiVersion: 'v1', kind: 'Secret', type: 'Opaque', metadata: { name: 'e2e-login', namespace: 'default' }, data: { password: btoa('old-password') } });
  const password = async () => atob((await api.get(`${secrets}/e2e-login`)).data.password);
  await ui.openDetails('Secrets', 'e2e-login');
  await ui.click('#drawer-content button', 'Reveal values');
  await step('a password is changed', async () => { await type('password', 'new-password'); await save(); }, password, 'new-password');
  await step('and rolled back', async () => { await type('password', 'old-password'); await save(); }, password, 'old-password');

  await Promise.all([api.remove(`${bindings}/e2e-deployers`), api.remove(`${maps}/e2e-settings`), api.remove(`${secrets}/e2e-login`)]);
  return { failures, done };
}

export const scenarios = [{ name: 'editors', run }];
