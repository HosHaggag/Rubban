// The preferences (preferences.json: settings, pinned clusters, cluster labels and tags). A save names
// the keys it changes; the server changes those and answers the whole object. So a window that holds
// an old copy, or one whose first read failed, cannot put that copy over what another one saved.
import { state, get, post } from './kit.js';

export async function loadPreferences() {
  state.preferences = await get('/api/preferences');
  return state.preferences;
}

let last = Promise.resolve();
// changes is a list of { path, value }: { path: ['clusters', 'prod', 'label'], value: 'Shop' }; null
// deletes. A change that depends on what is there, such as one more pinned cluster, is a function
// that answers the list: it runs on the preferences as they are now, read again just before.
// Saves run one after the other, so an older answer never replaces a newer one.
export function savePreferences(changes) {
  const save = last.then(async () => {
    if (typeof changes === 'function') {
      await loadPreferences().catch(() => { /* The save below fails too, and says why; or the file is damaged, and this starts a new one. */ });
      changes = changes();
    }
    state.preferences = await post('/api/preferences/merge', { changes });
    return state.preferences;
  });
  last = save.catch(() => {});
  return save;
}
