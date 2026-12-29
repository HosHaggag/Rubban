// The list a live feed is receiving before it is complete. The server sends reset, then items as each
// page of the first list arrives (the last chunk of a page carries `remaining`, the API server's
// estimate of what is still to come), then synced. Only table list views draw this partial list;
// everything that counts or acts on all items waits for synced.

export function createStaging() { return { map: null, remaining: 0 }; }

// Applies a reset or items message; returns true when the staged list changed.
export function stage(staging, message, keyOf) {
  if (message.type === 'reset') { staging.map = new Map(); staging.remaining = 0; return true; }
  if (message.type !== 'items' || !staging.map) return false;
  const items = message.items || [];
  for (const item of items) staging.map.set(keyOf(item), item);
  // Only the last chunk of a page carries `remaining`; the chunks before it (a page is sent in several)
  // count down the last estimate instead of dropping it, so the count does not flicker between
  // "500 of about 10,000…" and "Loading 750…" in the middle of a page.
  staging.remaining = Number.isFinite(message.remaining) && message.remaining > 0 ? message.remaining : Math.max(0, staging.remaining - items.length);
  return true;
}

// The partial list to draw, or null: nothing staged, or the feed already has a complete list (a
// relist after a lost connection keeps the complete list on screen until the new one is complete).
export function partialList(staging, synced) {
  if (synced || !staging.map || !staging.map.size) return null;
  const loaded = staging.map.size;
  return { items: [...staging.map.values()], loaded, total: staging.remaining ? loaded + staging.remaining : null };
}

// What a complete list becomes when the context behind it came to mean another cluster (a moved message):
// nothing, every object gone, and marked, so that a view says it is loading instead of "none found".
export function letGo(items) { return { changed: new Set(), deleted: new Set(items.keys()), map: new Map(), moved: true }; }
export const NOTHING_YET = { loaded: 0, total: null };

// "500 of about 10,000…" for a table's count while the rest arrives (the page's badge says Loading;
// the longer "Loading 500 of about 10,000…" pushed Columns onto a second toolbar line at 1280, and
// the table jumped back up when the list was complete). Without an estimate, "Loading 500…".
export function loadingText({ loaded, total }) {
  const number = value => value.toLocaleString('en-US');
  if (!loaded) return 'Loading…';
  return total && total > loaded ? `${number(loaded)} of about ${number(total)}…` : `Loading ${number(loaded)}…`;
}
