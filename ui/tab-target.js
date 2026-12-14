// Where to show something that belongs to another cluster, without changing the cluster of the tab in
// front (which would close the cluster it showed when no other tab has it). Pure.

// The id of the tab to switch to for `context`: the active tab when it already shows that cluster,
// else the first tab that does; null when a new tab must be opened for it.
export function tabForCluster(tabs, context, activeId) {
  const active = tabs.find(tab => tab.id === activeId);
  if (active?.context === context) return active.id;
  return tabs.find(tab => tab.context === context)?.id ?? null;
}
