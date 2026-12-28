// The editor in the details of a RoleBinding changes the subjects the cluster has now, not the ones it had
// when the details were opened: several changes in a row without closing the details, with somebody
// else's change in between. Every step is read back from the fake API server itself.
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

  await api.remove(`${bindings}/e2e-deployers`);
  return { failures, done };
}

export const scenarios = [{ name: 'editors', run }];
