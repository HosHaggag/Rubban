// What is typed into an editor and not saved yet. Closing the details (one click beside them does), another
// tab of them, or Esc in a dialog takes the editor away; the text is kept for as long as the window is open,
// in memory only, and is back in the editor when that opens again.
import { el, button } from './kit.js';

const drafts = new Map(); // key -> { draft, base }: what was typed, and the text it was typed over
// The key of an object's editor. The uid tells the object from one of the same name in another cluster.
export const draftKey = (selected, part) => JSON.stringify([selected.context, selected.item.metadata?.uid || [selected.resource, selected.namespace, selected.name], part]);
// The key of the text in Create: a manifest that names no namespace goes to the one Create was opened for,
// so the text comes back there and nowhere else.
export const createKey = ({ context, namespace }, kind) => JSON.stringify([context, 'create', namespace, kind || '']);
export const dropDraft = key => { drafts.delete(key); };

// The draft of one opened editor: `base` is what the cluster has now, `put` fills a draft into the editor
// and `discard` takes it out again. keep(draft) after every change, null when nothing differs any more.
export function openDraft(key, base, { put, discard, what = 'edit' }) {
  const kept = drafts.get(key);
  const began = kept ? kept.base : base;
  const note = el('div', { class: 'draft-note' });
  if (kept) {
    put(kept.draft);
    note.append(el('div', { class: 'callout info live-notice' },
      el('span', { text: `Your unsaved ${what} is back.${began === base ? '' : ' The object has changed in the cluster since you started it; Discard shows it as it is now.'}` }),
      button('Discard', () => { drafts.delete(key); note.replaceChildren(); discard(); }, 'compact')));
  }
  return { note, keep(draft) { if (draft === null) { drafts.delete(key); note.replaceChildren(); } else drafts.set(key, { draft, base: began }); } };
}

// The draft of an editor that is one text field.
export function textDraft(key, editor, what) {
  let base = editor.value;
  const fill = text => { editor.value = text; editor.dispatchEvent(new Event('input')); };
  const draft = openDraft(key, base, { put: text => { editor.value = text; }, discard: () => fill(base), what });
  const keep = () => draft.keep(editor.value === base ? null : editor.value);
  editor.addEventListener('input', keep);
  // saved(text): the text is no longer a draft, because the cluster took it or a template put it there.
  return { note: draft.note, saved(text) { base = text; keep(); } };
}
