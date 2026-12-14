// Where to show something that belongs to another cluster, without changing the cluster of the tab in
// front (which would close the cluster it showed when no other tab has it). Pure.

// The id of the tab to switch to for `context`: the active tab when it already shows that cluster,
// else the first tab that does; null when a new tab must be opened for it.
export function tabForCluster(tabs, context, activeId) {
  const active = tabs.find(tab => tab.id === activeId);
  if (active?.context === context) return active.id;
  return tabs.find(tab => tab.context === context)?.id ?? null;
}

// What a browser-style tab key asks for: 'new' (Ctrl+T), 'close' (Ctrl+W), 'next' or 'previous'
// (Ctrl+Tab, Ctrl+PageDown, Ctrl+PageUp, Shift for backwards), or null for any other key. 'blocked'
// while a dialog is open: a dialog acts on the cluster of the tab it was opened in, and switching or
// closing tabs under it would leave it open in front of another cluster.
export function tabKey(event, dialogOpen) {
  const mod = event.ctrlKey || event.metaKey;
  const key = String(event.key || '');
  let action = null;
  if (mod && !event.shiftKey && key.toLowerCase() === 't') action = 'new';
  else if (mod && !event.shiftKey && key.toLowerCase() === 'w') action = 'close';
  else if (event.ctrlKey && (key === 'Tab' || key === 'PageDown' || key === 'PageUp')) action = event.shiftKey || key === 'PageUp' ? 'previous' : 'next';
  return action && dialogOpen ? 'blocked' : action;
}

// Whether details asked for in `wanted` may open while `current` is the cluster in front. A view that
// switches cluster first and opens the details after can be overtaken by another switch (a click on
// another tab while the first cluster still loads); the details must then not open on the wrong one.
export const opensIn = (wanted, current) => !wanted || wanted === current;
