// How full a PersistentVolumeClaim is, from GET /api/volumes (the kubelet's own numbers). Pure.
import { formatBytes } from './format.js';

export const VOLUME_WARN = 0.85;
export const VOLUME_CRITICAL = 0.95;

// Indexes an /api/volumes answer by "namespace/name".
export function indexVolumes(data) {
  const map = new Map();
  for (const item of data?.items || []) map.set(`${item.namespace}/${item.name}`, item);
  return map;
}

// The fill of one claim: fractions of bytes and inodes used (NaN when not reported), the worse of the
// two, and its level: 'critical' from 95 %, 'warning' from 85 %, '' below.
export function volumeFill(usage) {
  if (!usage) return null;
  const bytes = usage.capacityBytes > 0 ? usage.usedBytes / usage.capacityBytes : NaN;
  const inodes = usage.inodes > 0 ? usage.inodesUsed / usage.inodes : NaN;
  const worst = Math.max(Number.isFinite(bytes) ? bytes : -1, Number.isFinite(inodes) ? inodes : -1);
  const fraction = worst < 0 ? NaN : worst;
  const level = fraction >= VOLUME_CRITICAL ? 'critical' : fraction >= VOLUME_WARN ? 'warning' : '';
  return { bytes, inodes, fraction, level, byInodes: Number.isFinite(inodes) && inodes === worst && !(bytes >= inodes) };
}

// "41 GB of 50 GB" (the bytes; inodes are mentioned only when they are the fuller side).
export function usedText(usage) {
  if (!usage || !(usage.capacityBytes > 0)) return '';
  return `${formatBytes(usage.usedBytes)} of ${formatBytes(usage.capacityBytes)}`;
}

const pct = f => `${Math.floor(f * 100)}%`;

// The Problems text for a filling claim, or null below the warning level.
export function volumeProblem(usage) {
  const fill = volumeFill(usage);
  if (!fill?.level) return null;
  const title = fill.level === 'critical' ? 'Volume almost full' : 'Volume filling up';
  const detail = fill.byInodes
    ? `${pct(fill.inodes)} of its inodes are used (${usage.inodesFree} left): new files will fail once they run out, even with free space`
    : `${pct(fill.bytes)} full: ${usedText(usage)}, ${formatBytes(usage.availableBytes)} left`;
  return { severity: fill.level, title, detail };
}
