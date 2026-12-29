// Text typed into an editor and not saved: a click beside the details, Esc or a look at another tab
// closes the editor, and the text is there when it opens again.
import { sleep } from '../cdp.mjs';
import { drive, cluster } from '../drive.mjs';

async function run(page, { apiUrl }) {
  const failures = []; const done = [];
  const ui = drive(page); const api = cluster(apiUrl);
  async function check(label, act) { try { await act(); done.push(label); } catch (error) { failures.push(`[drafts] ${label}: ${error.message}`); } }
  async function expect(what, read, ok, options) { const seen = await ui.until(read, ok, options); if (!ok(seen)) throw new Error(`${what}: ${JSON.stringify(seen)}`); }
  const maps = '/api/v1/namespaces/default/configmaps';
  await api.create(maps, { apiVersion: 'v1', kind: 'ConfigMap', metadata: { name: 'e2e-draft', namespace: 'default' }, data: { MODE: 'fast' } });

  const editor = '#drawer-content textarea.editor:not(.data-value)'; const TYPED = '# half an hour of work\n';
  const yaml = () => page.eval(`document.querySelector('${editor}')?.value || ''`);
  const note = where => page.eval(`document.querySelector('${where} .draft-note')?.textContent || ''`);
  const closed = () => page.eval(`document.querySelector('#drawer').classList.contains('hidden')`);
  const openYAML = async () => { await ui.openDetails('Config Maps', 'e2e-draft'); await page.click('#resource-tab-yaml'); await page.waitFor(editor); };
  const isBack = async () => { await expect('the editor holds', yaml, text => text.includes(TYPED)); await expect('the note', () => note('#drawer-content'), text => /^Your unsaved edit is back/.test(text)); };

  await openYAML();
  await page.click(editor); await page.type(null, TYPED); await sleep(200);
  await check('YAML typed is back after a click beside the details', async () => { await page.click('#main h1'); await expect('the details are closed', closed, Boolean); await openYAML(); await isBack(); });
  await check('and after Esc', async () => { await page.focus(editor); await page.press('Escape'); await expect('the details are closed', closed, Boolean); await openYAML(); await isBack(); });
  await check('and after a look at Events', async () => { await page.click('#resource-tab-events'); await sleep(500); await page.click('#resource-tab-yaml'); await page.waitFor(editor); await isBack(); });
  await check('Discard shows the object as the cluster has it, for good', async () => {
    await ui.click('#drawer-content .draft-note button', 'Discard'); await expect('the editor holds', yaml, text => text && !text.includes(TYPED));
    await page.click('#resource-tab-events'); await sleep(300); await page.click('#resource-tab-yaml'); await page.waitFor(editor);
    if (await note('#drawer-content')) throw new Error('the draft came back');
  });
  await check('an edit that was applied is not a draft', async () => {
    await page.eval(`(() => { const node = document.querySelector('${editor}'); node.value = node.value.replace('MODE: fast', 'MODE: slow'); node.dispatchEvent(new Event('input')); })()`);
    await ui.click('#drawer-content .review button', 'Review'); await ui.click('#drawer-content .review button', /^Apply 1/);
    await expect('the cluster has', async () => (await api.get(`${maps}/e2e-draft`)).data.MODE, value => value === 'slow');
    await ui.click('#toast-region .toast', /^Applied/); await openYAML();
    await expect('the editor holds', yaml, text => text.includes('MODE: slow')); if (await note('#drawer-content')) throw new Error(await note('#drawer-content'));
  });
  await check('text typed into Create is back after Esc', async () => {
    await page.press('Escape'); await page.click('#create-manifest'); await page.waitFor('#action-dialog textarea.editor');
    await page.click('#action-dialog textarea.editor'); await page.type(null, 'kind: ConfigMap\n'); await page.press('Escape'); await sleep(200);
    await page.click('#create-manifest'); await page.waitFor('#action-dialog textarea.editor');
    await expect('the editor holds', () => page.eval(`document.querySelector('#action-dialog textarea.editor').value`), text => text === 'kind: ConfigMap\n');
    await ui.click('#action-dialog .draft-note button', 'Discard'); await page.press('Escape');
  });
  await check('text typed into Create for one namespace is not there in another', async () => {
    const text = () => page.eval(`document.querySelector('#action-dialog textarea.editor')?.value`); const create = async namespace => { await page.eval(`(() => { const pick = document.querySelector('#namespace'); pick.value = '${namespace}'; pick.dispatchEvent(new Event('change')); })()`); await sleep(500); await page.click('#create-manifest'); await page.waitFor('#action-dialog textarea.editor'); };
    await create('ns-01'); await page.click('#action-dialog textarea.editor'); await page.type(null, 'kind: Secret\n'); await page.press('Escape'); await sleep(200);
    await create('ns-02'); if (await text() !== '') throw new Error(`for ns-02 it holds ${JSON.stringify(await text())}`); await page.press('Escape'); await sleep(200);
    await create('ns-01'); await expect('back for ns-01 it holds', text, value => value === 'kind: Secret\n');
    await ui.click('#action-dialog .draft-note button', 'Discard'); await page.press('Escape'); await create('*'); await page.press('Escape');
  });
  await api.remove(`${maps}/e2e-draft`).catch(() => {});
  return { failures, done };
}

export const scenarios = [{ name: 'drafts', run }];
