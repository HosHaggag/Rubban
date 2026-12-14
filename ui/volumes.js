// Volume usage for the views that show it (the PersistentVolumeClaims list and details, Problems).
// It reads GET /api/volumes only while one of them is open, at most once a minute (the backend
// reads each node at most once a minute too), and never blocks a list: rows show "—" until it answers.
import { indexVolumes } from './volumes-core.js';

const REFRESH_MS = 60_000;

export function createVolumeUsage({ api, timers = globalThis }) {
  let context = '';
  let byClaim = new Map();
  let version = 0;
  let permitted = null;
  let message = '';
  let watchers = 0;
  let timer = null;
  let controller = null;
  const listeners = new Set();
  const notify = () => { version++; for (const listener of [...listeners]) { try { listener(); } catch { /* keep other views updating */ } } };

  async function refresh() {
    if (!context || !watchers) return;
    const forContext = context;
    controller?.abort();
    controller = new AbortController();
    try {
      const data = await api('/api/volumes', { query: { context: forContext }, signal: controller.signal });
      if (forContext !== context) return;
      byClaim = indexVolumes(data);
      permitted = data.permitted !== false;
      message = data.permitted === false ? data.message || '' : (data.warnings || []).join(' · ');
    } catch (error) {
      if (error?.name === 'AbortError' || forContext !== context) return;
      message = error?.message || String(error);
    }
    notify();
  }
  const stop = () => { timers.clearInterval(timer); timer = null; controller?.abort(); controller = null; };
  const start = () => { if (timer || !context || !watchers) return; refresh(); timer = timers.setInterval(refresh, REFRESH_MS); };

  return {
    // Keeps the numbers of `next` fresh until signal aborts.
    watch(next, signal) {
      if (signal?.aborted) return;
      if (next !== context) { stop(); context = next; byClaim = new Map(); permitted = null; message = ''; notify(); }
      watchers++;
      start();
      signal?.addEventListener('abort', () => { watchers = Math.max(0, watchers - 1); if (!watchers) stop(); }, { once: true });
    },
    onChange(listener, signal) { if (signal?.aborted) return; listeners.add(listener); signal?.addEventListener('abort', () => listeners.delete(listener), { once: true }); },
    // A claim's usage; null when `forContext` is given and is not the cluster these numbers are from
    // (they stay after the last view stops watching, and another cluster's claim can have the same name).
    get(namespace, name, forContext) { return forContext && forContext !== context ? null : byClaim.get(`${namespace}/${name}`) || null; },
    get version() { return version; },
    get permitted() { return permitted; },
    get message() { return message; },
  };
}
