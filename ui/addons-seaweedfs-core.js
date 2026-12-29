// The numbers of the SeaweedFS page (addon-seaweedfs.js), from GET /api/addons/seaweedfs. Pure. null in
// that answer means not known, and is never shown as zero.
import { formatBytes, formatPercent } from './format.js';

// As for volume claims: amber from 85 %, red from 95 %.
export const fillTone = (used, total) => (!(total > 0) ? '' : used / total >= 0.95 ? 'bad' : used / total >= 0.85 ? 'warn' : 'good');
const sum = (list, key) => list.reduce((total, item) => total + (item[key] || 0), 0);
const count = value => value.toLocaleString('en-US');
const NOT_KNOWN = { value: '—', tone: '', detail: 'Not known' };

// The tiles of one installation: [{ title, value, detail, tone }]. Without health there are none. Six fit
// in a row of the smallest usual window, so Growth is there only while it is frozen.
export function healthTiles(health) {
  if (!health) return [];
  const servers = health.volumeServers;
  const volumes = sum(servers, 'volumes'); const slots = sum(servers, 'maxVolumes');
  const used = sum(servers, 'diskUsedBytes'); const disk = sum(servers, 'diskBytes');
  const readOnly = sum(servers, 'readOnly'); const errors = sum(servers, 'diskErrors'); const quarantined = sum(servers, 'quarantined');
  const from = `on ${count(servers.length)} volume server${servers.length === 1 ? '' : 's'}`;
  const ofServers = tile => (servers.length ? tile : NOT_KNOWN);
  const ofLeader = (value, tile) => (value === null || value === undefined ? NOT_KNOWN : tile(value));
  return [
    { title: 'Leader', ...ofLeader(health.leader, leader => (leader ? { value: leader, tone: 'good', detail: 'The master that leads', text: true } : { value: 'None', tone: 'bad', detail: 'No master leads: nothing can be written' })) },
    { title: 'Volumes', ...ofServers({ value: slots ? `${count(volumes)} of ${count(slots)} slots` : count(volumes), tone: fillTone(volumes, slots), text: true, detail: [from, health.writable === null || health.writable === undefined ? '' : `${count(health.writable)} writable`, health.crowded ? `${count(health.crowded)} almost full` : ''].filter(Boolean).join(' · ') }) },
    { title: 'Under-replicated', ...ofLeader(health.underReplicated, value => ({ value: count(value), tone: value ? 'bad' : 'good', detail: value ? 'Volumes with fewer copies than asked for' : 'Every volume has its copies' })) },
    { title: 'Read-only volumes', ...ofServers({ value: count(readOnly), tone: readOnly ? 'warn' : 'good', detail: readOnly ? 'They take no writes' : 'None' }) },
    { title: 'Disk used', ...ofServers({ value: disk ? formatPercent(used, disk) : '—', tone: fillTone(used, disk), detail: disk ? `${formatBytes(used)} of ${formatBytes(disk)}` : 'Not known' }) },
    { title: 'Disk errors', ...ofServers({ value: count(errors), tone: errors ? 'bad' : quarantined ? 'warn' : 'good', detail: quarantined ? `${count(quarantined)} volume${quarantined === 1 ? '' : 's'} set aside after read errors` : from }) },
    ...(health.growthFrozen ? [{ title: 'Growth', value: 'Frozen', tone: 'bad', detail: 'No new volumes are made' }] : []),
  ];
}

const TITLES = { master: 'Master', volume: 'Volume servers', filer: 'Filer', s3: 'S3', admin: 'Admin', worker: 'Worker' };
export const componentTitle = component => TITLES[component] || (/^volume-/.test(component) ? `${TITLES.volume} · ${component.slice(7)}` : component || '—');
export const readyTone = ({ ready, desired }) => (ready >= desired ? 'good' : ready ? 'warn' : 'bad');
