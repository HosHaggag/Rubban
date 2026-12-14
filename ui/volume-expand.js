// Expand… for a PersistentVolumeClaim: the new size goes through the same Review → Apply as the YAML
// editor (diff, server-side dry-run, production guard). Nothing here writes on its own.
import { el, get, modal, info, hooks } from './kit.js';
import { reviewBar } from './review.js';
import { canExpand, nextClaimSize, sizeProblem, expandManifest, claimSize } from './volumes-core.js';

export async function openExpand(context, namespace, name) {
  const pvc = await get('/api/resource', { context, resource: 'persistentvolumeclaims', namespace, name });
  const className = pvc.spec?.storageClassName;
  let storageClass = null;
  if (className) storageClass = await get('/api/resource', { context, resource: 'storageclasses', name: className }).catch(() => null);
  const current = claimSize(pvc);
  const verdict = canExpand(pvc, storageClass);
  if (!verdict.allowed) {
    modal(`Expand ${name}`, `PersistentVolumeClaim in ${namespace} on ${context}.`, el('div', {},
      info(verdict.why, 'warn'),
      el('p', { text: 'To get more space anyway: create a new, larger claim, copy the data across (a Job that mounts both, or the application\'s own backup and restore), then point the workload at the new claim. For a StatefulSet the claim template cannot be changed in place.' })));
    return;
  }
  const sizeInput = el('input', { type: 'text', value: nextClaimSize(current), 'aria-label': 'New size', spellcheck: 'false', class: 'compact-input' });
  const sizeNote = el('span', { class: 'muted', text: `Today: ${current}. A claim can only grow.` });
  const editor = el('textarea', { class: 'editor rs-manifest', readonly: true, spellcheck: 'false', 'aria-label': 'Manifest that will be applied' });
  const fill = () => {
    const problem = sizeProblem(sizeInput.value, current);
    sizeNote.textContent = problem || `Today: ${current}. A claim can only grow.`;
    sizeNote.className = problem ? 'warn-text' : 'muted';
    editor.value = problem ? '' : `${JSON.stringify(expandManifest(pvc, sizeInput.value), null, 2)}\n`;
    // The review marks itself stale on input: tell it the manifest changed.
    editor.dispatchEvent(new Event('input'));
  };
  sizeInput.addEventListener('input', fill);
  fill();
  const review = reviewBar({ editor, target: { context, namespace }, confirmText: `Grow PersistentVolumeClaim ${name}. A volume cannot shrink again.`, confirmName: name, destructive: true, onApplied: () => hooks.afterMutation?.() });
  modal(`Expand ${name}`, `PersistentVolumeClaim in ${namespace} on ${context}, StorageClass ${className || 'default'}. Review shows the diff and the server's dry-run before anything changes.`,
    el('div', { class: 'rs-apply-body' }, el('label', { class: 'inline-label' }, 'New size ', sizeInput), sizeNote, editor, review,
      el('p', { class: 'muted', text: 'Most drivers grow the volume online; some grow the file system only when a pod that uses it starts again. The claim\'s details show the progress.' })));
}
