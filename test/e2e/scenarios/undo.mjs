// The rollout card after Review → Apply in a Deployment's YAML tab. A change of the replicas makes no
// revision, so the card offers no Undo (it used to roll back to the revision before the running one); a
// new image does, and Undo brings back exactly the template that ran before.
import { sleep } from '../cdp.mjs';
import { drive, cluster } from '../drive.mjs';

const NAME = 'undo-demo';
const PATH = '/apis/apps/v1/namespaces/ns-00/deployments';

async function undo(page, { apiUrl }) {
  const failures = []; const done = [];
  const check = (ok, name, problem) => { if (ok) done.push(name); else failures.push(`[undo] ${name}: ${problem}`); };
  const { openDetails, click, until } = drive(page);
  const api = cluster(apiUrl);
  const read = () => api.get(`${PATH}/${NAME}`);
  const image = object => object.spec.template.spec.containers[0].image;
  const revision = object => Number(object.metadata.annotations?.['deployment.kubernetes.io/revision'] || 0);
  const settled = number => until(read, object => revision(object) === number && object.status?.updatedReplicas === object.spec.replicas && object.status?.availableReplicas === object.spec.replicas, { timeout: 30000 });
  const card = () => page.eval(`(() => { const card = [...document.querySelectorAll('.rollout-card')].find(node => node.querySelector('.rollout-title').textContent === '${NAME}'); if (!card) return null; const undo = [...card.querySelectorAll('.rollout-actions button')].find(node => /^(Undo|Scale back)/.test(node.textContent) && node.getClientRects().length); return { state: card.querySelector('.rollout-state').textContent, revision: card.querySelector('.rollout-rev').textContent, undo: undo?.textContent || '' }; })()`);
  // Changes the text of the YAML tab, reviews it and applies it.
  const edit = async (from, to) => {
    await page.waitForFunction(`document.querySelector('#drawer textarea.editor')?.value.includes(${JSON.stringify(from)})`, { timeout: 15000 });
    await page.eval(`(() => { const editor = document.querySelector('#drawer textarea.editor'); editor.value = editor.value.replace(${JSON.stringify(from)}, ${JSON.stringify(to)}); editor.dispatchEvent(new Event('input', { bubbles: true })); })()`);
    await click('#drawer .review button', 'Review');
    await click('#drawer .review button', /^Apply 1 change$/, { timeout: 20000 });
  };

  // Two revisions: 1 ran registry.example/undo:1, 2 runs registry.example/undo:2.
  const labels = { app: NAME };
  await api.create(PATH, { apiVersion: 'apps/v1', kind: 'Deployment', metadata: { name: NAME, namespace: 'ns-00' }, spec: { replicas: 2, selector: { matchLabels: labels }, template: { metadata: { labels }, spec: { containers: [{ name: 'app', image: 'registry.example/undo:1' }] } } } });
  await settled(1);
  await api.patch(`${PATH}/${NAME}`, { spec: { template: { spec: { containers: [{ name: 'app', image: 'registry.example/undo:2' }] } } } });
  const start = await settled(2);
  if (revision(start) !== 2) { failures.push(`[undo] the setup is at revision ${revision(start)}, not 2`); return { failures, done }; }

  await openDetails('Deployments', NAME);
  await click('#drawer .detail-tabs button', 'YAML');
  await edit('\n  replicas: 2\n', '\n  replicas: 3\n');
  await until(read, object => object.spec.replicas === 3);
  await until(card, now => now?.revision, { timeout: 15000 });
  await sleep(1500);
  const scaled = await card();
  check(scaled?.revision === 'rev 2' && !scaled.undo, 'after a change of replicas the card offers no Undo', JSON.stringify(scaled));

  await click('#drawer .detail-tabs button', 'Overview');
  await click('#drawer .detail-tabs button', 'YAML');
  await edit('image: registry.example/undo:2', 'image: registry.example/undo:3');
  const shipped = await until(card, now => now?.undo, { timeout: 30000 });
  check(shipped?.undo === 'Undo · back to rev 2', 'after a new image it goes back to the revision before', JSON.stringify(shipped));
  if (shipped?.undo) {
    await click('.rollout-card button', shipped.undo);
    const back = await until(read, object => image(object) === 'registry.example/undo:2', { timeout: 20000 });
    check(image(back) === 'registry.example/undo:2' && back.spec.replicas === 3, 'Undo brings the image back and keeps the replicas', `image ${image(back)}, ${back.spec.replicas} replicas`);
  }
  await api.remove(`${PATH}/${NAME}`);
  return { failures, done };
}

export const scenarios = [{ name: 'undo', run: undo }];
