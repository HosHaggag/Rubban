// What an imported kubeconfig runs to get credentials (the backend's `exec` list on an import), in
// words for the Clusters page: kubectl runs that program as you whenever one of its contexts opens.

const programOf = line => (String(line || '').split(' ')[0] || '').replace(/^.*[\\/]/, '');
const list = (names, word = 'and') => (names.length <= 1 ? names.join('') : `${names.slice(0, -1).join(', ')} ${word} ${names.at(-1)}`);

// The sentence shown after an import, or null when it runs nothing.
export function execNotice(entry) {
  const plugins = Array.isArray(entry?.exec) ? entry.exec : [];
  if (!plugins.length) return null;
  // One sentence per program, the cluster first and the command last: "Opening “lab” runs an unknown program, “…”, to get credentials."
  const sentences = plugins.map(plugin => `Opening ${list((plugin.contexts || []).map(name => `“${name}”`), 'or')} runs ${plugin.known ? `“${plugin.line}”` : `an unknown program, “${plugin.line}”,`} to get credentials.`);
  return { unknown: plugins.some(plugin => !plugin.known), text: `${sentences.join(' ')} Remove this import if you do not expect that.` };
}

// The short mark for the Clusters table's Source cell of one context, or null.
export function execMark(entry, context) {
  const plugin = (Array.isArray(entry?.exec) ? entry.exec : []).find(item => (item.contexts || []).includes(context));
  if (!plugin) return null;
  return { label: plugin.known ? `runs ${programOf(plugin.line)}` : `runs ${programOf(plugin.line)} (unknown program)`, title: `Opening this cluster runs: ${plugin.line}`, unknown: !plugin.known };
}
