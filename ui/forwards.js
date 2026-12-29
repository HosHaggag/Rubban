// Count of running port forwards for the sidebar badge. Pure apart from the injected timer, so it
// works on every page and is easy to test.
export const activeCount = items => items.filter(item => item.status === 'ready' || item.status === 'starting').length;

// Polls while any forward exists (a failing one still counts as present: it is being restarted).
// onItems gets every list with the time it was asked for; watched says that somebody looks at a
// forward now (a console is on screen), which then has to be known within seconds.
export function createForwardsPoller({ fetchItems, onCount, onItems = () => {}, watched = () => false, interval = 15000, watchedInterval = 2000, setTimer = setTimeout, clearTimer = clearTimeout, now = Date.now }) {
  let timer = null; let count = -1;
  // Takes a list the caller already has (the Port Forwarding page polls on its own).
  function observe(items, askedAt = now()) {
    const next = activeCount(items);
    if (next !== count) { count = next; onCount(next); }
    onItems(items, askedAt);
  }
  async function refresh() {
    clearTimer(timer); timer = null;
    const askedAt = now();
    let items = null;
    try { items = await fetchItems(); } catch { /* The next change or page visit tries again. */ }
    if (items) observe(items, askedAt);
    clearTimer(timer); // two at once leave one timer
    timer = items?.length || watched() ? setTimer(refresh, watched() ? watchedInterval : interval) : null;
  }
  return { refresh, observe, get count() { return Math.max(count, 0); } };
}

// The status cell of the Port Forwarding page.
export function statusText(forward) {
  if (forward.status === 'ready') return forward.restarts ? `ready · restarted ${forward.restarts}×` : 'ready';
  if (forward.status === 'error') return `error: ${forward.lastError || forward.error || 'the forward stopped'}`;
  return forward.status === 'stopped' ? 'stopped' : forward.restarts ? `starting · restarted ${forward.restarts}×` : 'starting';
}
export const statusLevel = forward => (forward.status === 'ready' ? 'good' : forward.status === 'error' ? 'bad' : forward.status === 'stopped' ? '' : 'warn');

// A session (a port forward, an exec terminal, a followed log) opened before the kubeconfig made its
// context name point at another cluster keeps its connection to the old one; the server marks it.
export const serverChangedTitle = 'Still on the previous cluster';
// The context name in quotes (a name such as "default" reads as a word otherwise); several names for
// the forwards list.
export const serverChangedText = (context, next) => {
  const names = String(context).split(', ');
  const quoted = names.map(name => `“${name}”`).join(', ');
  return `${quoted} now ${names.length > 1 ? 'point' : 'points'} at another cluster in your kubeconfig. This is still connected to the cluster ${names.length > 1 ? 'they' : 'it'} pointed at before. ${next}`;
};
// The note above the Port forwarding list: there is no single "this" there, so it names the forwards.
export const forwardsMovedText = contexts => {
  const quoted = contexts.map(name => `“${name}”`).join(', ');
  return contexts.length > 1
    ? `${quoted} now point at other clusters in your kubeconfig. Forwards marked “${serverChangedTitle}” still reach the clusters they pointed at before; restart them to reach the new ones.`
    : `${quoted} now points at another cluster in your kubeconfig. Forwards marked “${serverChangedTitle}” still reach the cluster it pointed at before; restart them to reach the new one.`;
};
