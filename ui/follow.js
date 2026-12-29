// The details of an object follow it by themselves, whatever page is behind them: which live feed they
// listen to, and what a batch of that feed says about the object they show. Pure.

// The feed to follow `selected` with. One that is open already and carries the object is shared (the list
// it was opened from, the lists Problems watches; `carries` tells); else the object gets a watch of its
// own, which ends with the details instead of being kept for a return to the page.
export function feedFor({ context, namespace, resource, name }, carries) {
  const scope = ['*', namespace].find(scope => scope && carries(context, scope, resource));
  if (scope) return { context, resource, namespace: scope };
  return { context, resource, namespace: namespace || '*', fieldSelector: `metadata.name=${name}`, keep: false };
}

// Resource versions count up. Where a server's are not numbers, a different one is taken for a later one.
const later = (a, b) => a !== b && (!/^\d+$/.test(a) || !/^\d+$/.test(b) || BigInt(a) > BigInt(b));

// What a batch means for the object `shown` with this key: 'deleted', its later version, or null. The
// first batch is the list as it stands: it may hold a change made since the object was read, or an older
// version than the one read.
export function newsOf(shown, key, change, first = false) {
  if (change.deleted.has(key)) return 'deleted';
  if (!first && !change.changed.has(key)) return null;
  const item = change.map.get(key);
  return item && later(item.metadata?.resourceVersion || '', shown.metadata?.resourceVersion || '') ? item : null;
}
