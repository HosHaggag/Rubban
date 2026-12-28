// The page's only entry script. The theme comes first, so the first paint has the right colours. Then
// what the page remembers is read, and only then is the app loaded: its modules read their tabs,
// columns and filters while they load, and find them in memory.
import { applyTheme, storedTheme } from './theme.js';
import { store } from './store.js';

applyTheme(storedTheme());
await store.init();
await import('./app.js');
