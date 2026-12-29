// The page of the SeaweedFS add-on: for each installation in the cluster its health (from the metrics
// pages of its master and volume server pods), its components, its volume servers and the addresses
// programs use. Read again every half minute while it is on screen.
import { state, el, actions, badge, button, copyButton, displayError, get, info, link, loading, page } from './kit.js';
import { formatBytes, formatPercent } from './format.js';
import { changeCheck } from './redraw.js';
import { simpleTable } from './detail-common.js';
import { healthTiles, fillTone, componentTitle, readyTone } from './addons-seaweedfs-core.js';

const EVERY = 30000;

// lent, from addons.js: { addon, context, signal, namespace(), sections(), follow(draw), notFound(),
// documentation, openWorkload(kind, namespace, name) }.
export function seaweedPage({ addon, context, signal, namespace, sections, follow, notFound, documentation, openWorkload }) {
  const refresh = button('↻ Refresh', () => read(), 'compact');
  const root = page(addon.name, addon.summary, actions(documentation, refresh));
  const installations = el('div', {}, loading('Reading SeaweedFS…')); const rest = el('div');
  root.append(installations, rest);
  let answer = null; let failure = null;
  const news = changeCheck();

  function draw() {
    if (failure && !answer) { if (news('main', failure.message)) installations.replaceChildren(displayError(failure, '', { retry: () => read() })); return; }
    if (!answer) return;
    if (news('main', [answer, failure?.message])) installations.replaceChildren(...(failure ? [info(`The numbers could not be read again: ${failure.message}`, 'warn')] : []), ...(answer.length ? answer.map(installation) : [notFound()]));
    drawRest();
  }
  // Its consoles and kinds come from the scan of the cluster.
  function drawRest() {
    const parts = sections().filter(Boolean);
    if (news('rest', parts.map(node => node.innerHTML))) rest.replaceChildren(...(answer?.length ? parts : []));
  }

  function installation(item) {
    const { health } = item;
    const notes = [...item.notes, ...(health?.notes || [])];
    const open = (kind, name) => openWorkload(kind, item.namespace, name);
    return el('section', { class: 'addon-installation' },
      el('div', { class: 'section-label' }, el('h2', { text: `${item.namespace} / ${item.name}` }), el('span', { text: item.version ? `version ${item.version}` : '' })),
      health ? el('div', { class: 'addon-tiles' }, healthTiles(health).map(tile => el('div', { class: `card ${tile.tone}` }, el('div', { class: 'card-label', text: tile.title }), el('div', { class: `card-value${tile.text ? ' text' : ''}`, text: tile.value, title: tile.value }), el('div', { class: 'card-detail', text: tile.detail })))) : null,
      notes.length ? el('div', { class: `callout ${health ? 'warn' : 'info'}` }, notes.map(text => el('p', { text }))) : null,
      el('div', { class: 'addon-columns' },
        el('div', {}, el('h3', { class: 'mini-title', text: 'Components' }), simpleTable(item.components, [
          ['Component', row => componentTitle(row.component)], ['Workload', row => link(row.name, () => open(row.kind, row.name))], ['Kind', row => row.kind], ['Ready', row => badge(`${row.ready}/${row.desired}`, readyTone(row))],
        ], { emptyText: 'No workloads.', onRow: row => open(row.kind, row.name) })),
        el('div', {}, el('h3', { class: 'mini-title', text: 'Addresses in the cluster' }), simpleTable(item.endpoints, [
          ['For', row => row.what], ['Address', row => el('span', { class: 'mono', text: row.address })], ['', row => { const copy = copyButton(row.address); copy.setAttribute('aria-label', `Copy the ${row.what} address`); return copy; }],
        ], { emptyText: 'No Services.' }))),
      health?.volumeServers.length ? [el('h3', { class: 'mini-title', text: 'Volume servers' }), simpleTable(health.volumeServers, [
        ['Pod', row => row.pod], ['Volumes', row => badge(row.maxVolumes ? `${row.volumes} of ${row.maxVolumes}` : String(row.volumes), fillTone(row.volumes, row.maxVolumes))], ['Read-only', row => badge(String(row.readOnly), row.readOnly ? 'warn' : '')],
        ['Disk used', row => (row.diskBytes ? badge(`${formatBytes(row.diskUsedBytes)} of ${formatBytes(row.diskBytes)} (${formatPercent(row.diskUsedBytes, row.diskBytes)})`, fillTone(row.diskUsedBytes, row.diskBytes)) : '—')],
        ['Disk errors', row => badge(String(row.diskErrors), row.diskErrors ? 'bad' : '')], ['Set aside', row => badge(String(row.quarantined), row.quarantined ? 'warn' : '')],
      ])] : null);
  }

  async function read() {
    refresh.disabled = true;
    try { answer = (await get('/api/addons/seaweedfs', { context, namespace: namespace() }, { signal })).instances; failure = null; } catch (error) { if (signal.aborted) return; failure = error; }
    refresh.disabled = false;
    if (state.context === context) draw();
  }
  follow(() => { if (answer) draw(); });
  read();
  const timer = setInterval(() => { if (!document.hidden && !refresh.disabled) read(); }, EVERY);
  signal.addEventListener('abort', () => clearInterval(timer), { once: true });
  return root;
}
