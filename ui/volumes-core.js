// How full a PersistentVolumeClaim is, from GET /api/volumes (the kubelet's own numbers). Pure.
import { formatBytes, parseMemory } from './format.js';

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
// Bytes are counted as df counts them, used / (used + available): the capacity includes the blocks
// the file system keeps for root (5 % on ext4), which the application cannot write, so a claim with
// nothing left would otherwise read about 95 %. Without an available figure, used / capacity. A storage
// driver that gives none reaches the kubelet's answer as 0 available, so 0 counts only when the used
// figure is near it too.
export function volumeFill(usage) {
  if (!usage) return null;
  const { usedBytes: used, capacityBytes: capacity, availableBytes: available } = usage;
  const usable = available > 0 || (available === 0 && used >= capacity * VOLUME_WARN) ? used + available : capacity;
  const bytes = usable > 0 ? Math.min(1, used / usable) : NaN;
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
    : `${pct(fill.bytes)} full: ${usedText(usage)}${Number.isFinite(usage.availableBytes) ? `, ${formatBytes(usage.availableBytes)} left` : ''}`;
  return { severity: fill.level, title, detail };
}

// ---- Expanding a claim ----------------------------------------------------------------------------
const GI = 2 ** 30;
const LAST_APPLIED = 'kubectl.kubernetes.io/last-applied-configuration';

// Whether a claim can grow: its StorageClass must allow expansion. storageClass is null when it could
// not be read. Returns { allowed, why }.
export function canExpand(pvc, storageClass) {
  if (pvc?.status?.phase !== 'Bound') return { allowed: false, why: 'Only a bound claim can be expanded.' };
  if (!storageClass) return { allowed: false, why: `Its StorageClass${pvc.spec?.storageClassName ? ` ${pvc.spec.storageClassName}` : ''} could not be read, so Rubban cannot tell whether it may grow.` };
  if (storageClass.allowVolumeExpansion !== true) return { allowed: false, why: `StorageClass ${storageClass.metadata?.name} does not allow expansion (allowVolumeExpansion is not true).` };
  return { allowed: true, why: '' };
}

// The next sensible size, as a quantity: half as much again, rounded up to whole GiB (10 GiB steps
// from 100 GiB), and never less than 1 GiB more.
export function nextClaimSize(current) {
  const bytes = parseMemory(current);
  if (!Number.isFinite(bytes) || bytes <= 0) return '';
  const step = bytes >= 100 * GI ? 10 : 1;
  const gi = Math.max(Math.ceil(bytes / GI) + 1, Math.ceil((bytes * 1.5) / GI / step) * step);
  return `${gi}Gi`;
}

// The current size a claim asks for (spec), falling back to what it has (status).
export const claimSize = pvc => pvc?.spec?.resources?.requests?.storage || pvc?.status?.capacity?.storage || '';

// Checks a size typed by the user: a quantity, and larger than today. Returns an error text or ''.
export function sizeProblem(size, current) {
  const next = parseMemory(size); const now = parseMemory(current);
  if (!/^\d+(\.\d+)?(Ki|Mi|Gi|Ti|Pi|K|M|G|T|P)?$/.test(String(size || '').trim()) || !Number.isFinite(next)) return 'Enter a size such as 75Gi.';
  if (Number.isFinite(now) && next <= now) return `The new size must be larger than today's ${current}: a claim cannot shrink.`;
  return '';
}

// The manifest the review applies: the claim as last applied (so kubectl apply changes nothing else),
// or a bare one, with the new size.
export function expandManifest(pvc, size) {
  const meta = pvc?.metadata || {};
  let base = null;
  try { const parsed = JSON.parse(meta.annotations?.[LAST_APPLIED] || 'null'); if (parsed?.kind === 'PersistentVolumeClaim' && parsed?.metadata?.name === meta.name) base = parsed; } catch { /* broken annotation */ }
  const manifest = JSON.parse(JSON.stringify(base || { apiVersion: 'v1', kind: 'PersistentVolumeClaim', metadata: { name: meta.name, namespace: meta.namespace } }));
  manifest.metadata = { ...(manifest.metadata || {}), name: meta.name, namespace: meta.namespace };
  manifest.spec ??= {}; manifest.spec.resources ??= {};
  manifest.spec.resources.requests = { ...(manifest.spec.resources.requests || {}), storage: String(size).trim() };
  return manifest;
}

// What Kubernetes reports while a claim grows, in plain words, or '' when nothing is going on.
export function resizeStatus(pvc) {
  const conditions = pvc?.status?.conditions || [];
  if (conditions.some(c => c.type === 'FileSystemResizePending' && c.status === 'True')) return 'The volume has grown; its file system grows when a pod that uses it starts again (restart the pod to finish).';
  if (conditions.some(c => c.type === 'Resizing' && c.status === 'True')) return 'The storage driver is growing the volume.';
  const failed = conditions.find(c => /ResizeFailed|ControllerResizeError|NodeResizeError/.test(c.type || c.reason || '') && c.status === 'True');
  if (failed) return `The resize failed: ${failed.message || failed.reason}`;
  const requested = parseMemory(pvc?.spec?.resources?.requests?.storage); const has = parseMemory(pvc?.status?.capacity?.storage);
  if (Number.isFinite(requested) && Number.isFinite(has) && requested > has) return `Asked for ${pvc.spec.resources.requests.storage}, has ${pvc.status.capacity.storage}: waiting for the storage driver.`;
  return '';
}
