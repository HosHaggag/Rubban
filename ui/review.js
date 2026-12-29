// Review → Apply for YAML editors: the exact diff, the objects it touches, kubectl's warnings and the
// admission result are shown before anything is applied, and Apply stays disabled until a successful
// review of exactly the text in the editor.
import { el, button, post, task, toast, confirmAction, hooks } from './kit.js';
import { parseUnified, renderUnified, fileCount, alignRows, foldUnchanged, toUnified } from './diff.js';
import { runReview } from './review-core.js';

const objectLabel = object => `${object.kind} ${object.name} (${object.created ? 'create' : object.changed ? 'update' : 'unchanged'})`;

// editor: the textarea. target: { context, namespace }. patch: { resource, name } when the text is a
// strategic-merge patch (JSON) of that object: only what it names changes, where a manifest puts back
// every field it holds. confirmText/confirmName feed the production guard (destructive: ask on
// production clusters). onApplied runs after a successful apply, with the text applied. Returns the node to place under the editor.
export function reviewBar({ editor, target, patch = null, confirmText, confirmName, onApplied, applyClass = 'primary', destructive = false }) {
  const route = patch ? '/api/patch' : '/api/apply';
  const bodyOf = text => (patch ? { ...target, ...patch, type: 'strategic', patch: JSON.parse(text) } : { ...target, yaml: text });
  const results = el('div', { class: 'review-result' });
  const applyButton = el('button', { type: 'button', class: applyClass, disabled: true }, 'Apply');
  let reviewed = null; // { yaml, hash, count, objects }

  const stale = () => { reviewed = null; applyButton.disabled = true; applyButton.textContent = 'Apply'; };
  editor.addEventListener('input', () => { if (reviewed) { stale(); results.prepend(el('div', { class: 'callout info', text: 'The manifest changed since the review. Review it again.' })); } });

  // A manifest's review carries kubectl's diff, a patch's the object before and after it.
  const linesOf = answer => parseUnified(patch ? (answer.changed ? toUnified(foldUnchanged(alignRows(answer.before, answer.after)), 'now', 'after this change') : '') : answer.diff);
  const show = answer => {
    const lines = linesOf(answer);
    const nodes = [];
    if (answer.error) nodes.push(el('div', { class: 'callout error review-error' }, el('strong', { text: `The cluster refused this ${patch ? 'change' : 'manifest'}. ` }), el('pre', { class: 'review-error-text', text: answer.error })));
    if (answer.warnings?.length) nodes.push(el('div', { class: 'callout warn review-warnings' }, answer.warnings.map(text => el('div', { text }))));
    if (answer.objects?.length) nodes.push(el('ul', { class: 'review-objects' }, answer.objects.map(object => el('li', { text: objectLabel(object) }))));
    if (lines.length) nodes.push(renderUnified(lines));
    else if (!answer.error) nodes.push(el('p', { class: 'muted', text: patch ? 'No changes: the object already has these values.' : 'No changes: the cluster already has this manifest.' }));
    results.replaceChildren(...nodes);
  };

  const review = task(async () => {
    const yaml = editor.value;
    if (!yaml.trim()) throw new Error('Enter a YAML manifest first.');
    stale();
    results.replaceChildren(el('p', { class: 'muted', text: 'Asking the cluster what would change…' }));
    const outcome = await runReview({ yaml, request: text => post(`${route}/preview`, bodyOf(text), { context: target.context }), current: () => editor.value });
    if (outcome.kind === 'stale') { results.replaceChildren(el('div', { class: 'callout info', text: 'The manifest changed during the review. Review it again.' })); return; }
    if (outcome.kind === 'error') { results.replaceChildren(el('div', { class: 'callout error review-error' }, el('strong', { text: 'The review failed. ' }), el('pre', { class: 'review-error-text', text: outcome.message }))); return; }
    const answer = outcome.answer;
    show(answer);
    if (!answer.error && answer.changed && answer.previewHash) {
      const count = fileCount(linesOf(answer)) || answer.objects?.length || 1;
      reviewed = { yaml, hash: answer.previewHash, count, objects: answer.objects || [] };
      applyButton.disabled = false;
      applyButton.textContent = `Apply ${count} change${count === 1 ? '' : 's'}`;
    }
  });

  applyButton.addEventListener('click', task(async () => {
    if (!reviewed || editor.value !== reviewed.yaml) { stale(); throw new Error('Review the manifest again before applying.'); }
    if (!await confirmAction(confirmText, confirmName, { destructive, context: target.context })) return;
    applyButton.disabled = true;
    const { yaml, hash, objects } = reviewed;
    try {
      // Changed Deployments, StatefulSets and DaemonSets get a live rollout card. They are read before
      // they change, so that Undo on it knows whether there is something to go back from, and to what.
      const changed = objects.filter(object => object.changed).map(object => ({ context: target.context, namespace: object.namespace || target.namespace, kind: object.kind, name: object.name, created: object.created }));
      const before = await Promise.all(changed.map(ref => (ref.created ? null : hooks.beforeRollout?.(ref))));
      const response = await post(route, { ...bodyOf(yaml), previewHash: hash }, { context: target.context });
      results.replaceChildren(el('pre', { class: 'output', text: response.output }));
      toast('Applied.');
      reviewed = null; applyButton.textContent = 'Apply';
      onApplied?.(yaml);
      changed.forEach((ref, index) => hooks.trackRollout?.(ref, { action: ref.created ? 'create' : 'apply', before: before[index] ?? null }));
    } catch (error) { applyButton.disabled = false; throw error; }
  }));

  return el('div', { class: 'review' }, el('div', { class: 'form-actions' }, button('Review', review, 'compact'), applyButton), results);
}
