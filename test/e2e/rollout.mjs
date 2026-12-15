// The rollout card: Restart a Deployment from Ctrl+K, follow it to Complete on the fake server's
// Deployment controller, then Undo it (on a cluster tagged production, through the guard, where a
// wrong name and Escape change nothing) and follow the rollback to the previous template. Checked in the fake server's request log and
// in the Deployment's revision.
import { sleep } from './cdp.mjs';

const card = page => page.eval(`[...document.querySelectorAll('.rollout-card')].filter(e => e.offsetParent).map(e => e.innerText.replace(/\\s+/g, ' ')).join(' || ')`);

export async function smokeRollout(page, { apiUrl, namespace = 'ns-03', name = 'app-3' } = {}) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[rollout] ${text}`);
  const seq = async () => (await (await fetch(`${apiUrl}/_fakeapi/requests?after=999999999`)).json()).next;
  const writesAfter = async n => ((await (await fetch(`${apiUrl}/_fakeapi/requests?after=${n}`)).json()).items || []).filter(r => r.method !== 'GET');
  const deployment = async () => (await fetch(`${apiUrl}/apis/apps/v1/namespaces/${namespace}/deployments/${name}`)).json();
  const revision = d => Number(d.metadata?.annotations?.['deployment.kubernetes.io/revision']);
  const waitCard = async (re, seconds) => { for (let i = 0; i < seconds * 2; i++) { const text = await card(page); if (re.test(text)) return text; await sleep(500); } return null; };

  const before = await deployment();
  const rev0 = revision(before);
  const n0 = await seq();
  await page.press('Control+k'); await page.waitFor('#command-search'); await page.type('#command-search', `restart ${name}`); await sleep(1200);
  const picked = await page.eval(`(() => { const o = [...document.querySelectorAll('#command-dialog button')].find(b => b.innerText.includes('Restart') && b.innerText.includes(${JSON.stringify(`${namespace}/${name}`)})); if (!o) return false; o.setAttribute('data-e2e', 'restart'); return true; })()`);
  if (!picked) { await page.press('Escape'); return { failures: [`[rollout] Ctrl+K offers no "Restart Deployment ${namespace}/${name}"`], done }; }
  await page.click('[data-e2e="restart"]');
  const complete = await waitCard(new RegExp(`${name}.*Complete.*rev ${rev0 + 1}`), 20);
  if (!complete) fail(`the card did not reach Complete at rev ${rev0 + 1} within 20 s: ${await card(page)}`);
  const restartWrites = await writesAfter(n0);
  if (restartWrites.length !== 1 || !restartWrites[0].path.startsWith(`/apis/apps/v1/namespaces/${namespace}/deployments/${name}`)) fail(`restart writes: ${restartWrites.map(r => `${r.method} ${r.path}`).join(', ') || 'none'}`);
  done.push('restart followed to Complete');

  const undo = await page.eval(`(() => { const b = [...document.querySelectorAll('.rollout-card button')].find(b => /^Undo/.test(b.innerText.trim()) && b.offsetParent); if (!b) return ''; b.setAttribute('data-e2e', 'undo'); return b.innerText.trim(); })()`);
  if (!undo.includes(`rev ${rev0}`)) { fail(`no "Undo · back to rev ${rev0}" on the card: "${undo}"`); return { failures, done }; }
  const production = /production/i.test(await card(page));
  const n1 = await seq();
  await page.click('[data-e2e="undo"]'); await sleep(800);
  const guard = await page.eval(`(() => { const d = [...document.querySelectorAll('dialog[open]')].find(d => /Type \\S+ to continue/.test(d.innerText)); if (!d) return ''; d.querySelector('input').setAttribute('data-e2e', 'guard'); return d.innerText.replace(/\\s+/g, ' '); })()`);
  if (production) {
    // The production guard: a wrong name keeps Confirm disabled; Escape writes nothing.
    if (!guard.includes(`Type ${name} to continue`)) { fail(`Undo on a production cluster did not ask for the name: "${guard.slice(0, 120)}"`); return { failures, done }; }
    await page.type('[data-e2e="guard"]', `${name}-wrong`); await page.press('Enter'); await sleep(800);
    await page.press('Escape'); await sleep(800);
    if ((await writesAfter(n1)).length) fail('a wrong name or Escape in the guard still wrote to the cluster');
    await page.eval(`document.querySelector('[data-e2e="undo"]')?.click()`); await sleep(800);
    await page.eval(`[...document.querySelectorAll('dialog[open]')].find(d => /Type \\S+ to continue/.test(d.innerText))?.querySelector('input')?.setAttribute('data-e2e', 'guard')`);
    await page.type('[data-e2e="guard"]', name); await page.press('Enter');
  } else if (guard) fail(`Undo on a cluster not tagged production asked for the name: "${guard.slice(0, 120)}"`);
  const undone = await waitCard(new RegExp(`Undo to rev ${rev0}.*Complete|Complete.*Undo to rev ${rev0}`), 20);
  if (!undone) fail(`the card did not follow the Undo to Complete within 20 s: ${await card(page)}`);
  const after = await deployment();
  if (revision(after) !== rev0 + 2) fail(`after Undo the Deployment is at revision ${revision(after)}, expected ${rev0 + 2}`);
  if (JSON.stringify(after.spec?.template?.metadata?.annotations || {}) !== JSON.stringify(before.spec?.template?.metadata?.annotations || {})) fail('after Undo the pod template is not the one before the restart');
  done.push(production ? 'undo through the guard followed to Complete' : 'undo followed to Complete');
  return { failures, done };
}
