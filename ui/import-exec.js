// What an imported kubeconfig runs to get credentials (the backend's `exec` list on an import), in
// words for the Clusters page: kubectl runs that program as you whenever one of its contexts opens.

const programOf = line => (String(line || '').split(' ')[0] || '').replace(/^.*[\\/]/, '');
const list = names => (names.length <= 1 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`);

// The sentence shown after an import, or null when it runs nothing.
export function execNotice(entry) {
  const plugins = Array.isArray(entry?.exec) ? entry.exec : [];
  if (!plugins.length) return null;
  const parts = plugins.map(plugin => `${plugin.known ? '' : 'an unknown program, '}“${plugin.line}”, when you open ${list(plugin.contexts || [])}`);
  return { unknown: plugins.some(plugin => !plugin.known), text: `This kubeconfig runs ${list(parts)}, to get credentials. Remove it now if you do not expect that.` };
}

// The short mark for the Clusters table's Source cell of one context, or null.
export function execMark(entry, context) {
  const plugin = (Array.isArray(entry?.exec) ? entry.exec : []).find(item => (item.contexts || []).includes(context));
  if (!plugin) return null;
  return { label: plugin.known ? `runs ${programOf(plugin.line)}` : `runs ${programOf(plugin.line)} (unknown program)`, title: `Opening this cluster runs: ${plugin.line}`, unknown: !plugin.known };
}
