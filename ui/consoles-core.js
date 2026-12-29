// Embedded consoles: the parts that need no page, so Node can test them (consoles-core.test.mjs).
import { serverChangedText } from './forwards.js';

// Open consoles in all; the one not looked at for the longest closes for a new one.
export const OPEN_LIMIT = 4;
const PLACES_KEPT = 50;

// One console per instance of a product in a cluster.
export const consoleKey = (context, id, instance) => JSON.stringify([context, id, instance.id, instance.port]);

// ---- Which instance ---------------------------------------------------------------------------
export const inNamespace = (items, namespace) => items.filter(item => namespace === '*' || item.namespace === namespace);
// The one on screen stays while it is in the list, then comes the one chosen last, then the first.
export const chooseInstance = (items, shown, chosen) => items.find(item => item.id === shown) || items.find(item => item.id === chosen) || items[0] || null;
// Whether a list read again says anything new (the numbers of ready pods change all the time).
export const sameInstances = (a, b) => JSON.stringify(a) === JSON.stringify(b);

// The consoles to close before one more opens: those not looked at for the longest, never the one in front.
export function toClose(entries, limit = OPEN_LIMIT) {
  const behind = entries.filter(entry => !entry.front).sort((a, b) => a.shownAt - b.shownAt);
  return behind.slice(0, Math.max(0, entries.length + 1 - limit));
}

// ---- Places -----------------------------------------------------------------------------------
// A key such as access_token, apiKey or client_secret: an address with one is not written down.
const credentialKey = name => /token|secret|passw(or)?d/i.test(name) || /(^|[^a-z])(code|state|key)$/i.test(name) || /[a-z](Code|State|Key)$/.test(name);
export function secretPlace(place) {
  const [address, hash = ''] = String(place).split(/#(.*)/s);
  const query = text => (text.includes('?') ? text.slice(text.indexOf('?') + 1) : '');
  // A sign-in that comes back through the hash (#access_token=…) has no question mark.
  const texts = [query(address), query(hash) || (/^[^/!]*=/.test(hash) ? hash : '')];
  return texts.some(text => [...new URLSearchParams(text).keys()].some(credentialKey));
}

// places: { [key]: "/path?query#hash" }, the newest last. Returns the same object when nothing changed.
export function rememberPlace(places, key, place) {
  if (typeof place !== 'string' || !place.startsWith('/') || place.length > 2000 || places[key] === place || secretPlace(place)) return places;
  const { [key]: _old, ...others } = places;
  return Object.fromEntries([...Object.entries(others), [key, place]].slice(-PLACES_KEPT));
}

// The console's origin for this page: under the host name the page itself was opened with, because
// the browser takes 127.0.0.1 and localhost for two sites and refuses a cookie across them.
export const originFor = (opened, hostname) => `http://${hostname === 'localhost' ? 'localhost' : '127.0.0.1'}:${new URL(opened.origin).port}`;
// Where a frame starts: the place, when it is one of this console's own.
export function frameAddress(origin, place) {
  if (typeof place === 'string' && place.startsWith('/')) { try { const url = new URL(place, origin); if (url.origin === origin) return url.href; } catch { /* The start page, then. */ } }
  return `${origin}/`;
}

// ---- What the bar says ------------------------------------------------------------------------
// The tunnel of the console whose proxy listens on port, from the list of port forwards: the
// forward's id changes when it is started again, embedPort does not.
export function tunnelOf(forwards, port) {
  const forward = forwards.find(item => item.embedPort === port);
  if (!forward) return { state: 'stopped' };
  if (forward.serverChanged) return { state: 'moved', connected: forward.status === 'ready', why: forward.lastError || '' };
  return { state: forward.status === 'ready' ? 'up' : 'lost', localPort: forward.localPort };
}

// "Secret mq-default-user (username, password)": where a login comes from. The catalog and RabbitMQ
// describe each half as "Secret <name> › <key>" or in words.
export function sourceOf(login) {
  if (!login) return '';
  const [user, password] = [login.username, login.password].map(text => /^Secret (\S+) › (.+)$/.exec(text || ''));
  if (user && password && user[1] === password[1]) return `Secret ${user[1]} (${user[2]}, ${password[2]})`;
  return login.username === login.password ? login.username : `${login.username} and ${login.password}`;
}
const secretOf = login => sourceOf(login).replace(/^(Secret \S+) \(.*\)$/, '$1');

const sentence = text => String(text || '').trim().replace(/[.…]+$/, '');
// The status line of a console: { text, level }. phase is what its page said last.
export function statusLine({ phase, tunnel = { state: 'up' }, product, service, context, user, login, reason }) {
  const as = user ? ` as ${user}` : '';
  if (phase === 'opening') return { text: 'Connecting…', level: '' };
  if (phase === 'failed') return { text: 'Not connected', level: 'bad' };
  if (tunnel.state === 'stopped') return { text: 'The port forward was stopped.', level: 'bad' };
  if (tunnel.state === 'moved') return { text: tunnel.connected ? serverChangedText(context, 'Reload the console to open it on the new one.') : tunnel.why, level: 'warn' };
  if (tunnel.state === 'lost' || phase === 'waiting') return { text: `Reconnecting: the tunnel to ${service} was lost`, level: 'warn' };
  switch (phase) {
    case 'signing-in': return { text: `Signing in${as}…`, level: '' };
    case 'signed-in': return { text: `Signed in${as}`, level: 'good' };
    case 'open': return { text: 'Open', level: 'good' };
    case 'signed-out': return { text: 'Signed out. Sign in by hand, or reload the console.', level: '' };
    case 'refused': return { text: `${product} refused the login${login ? ` from ${secretOf(login)}` : ''}. Sign in by hand.`, level: 'bad' };
    case 'no-answer': return { text: `The sign-in to ${product} led nowhere. Reload the console, or sign in by hand.`, level: 'bad' };
    case 'unreadable': return { text: reason ? `The login could not be read: ${sentence(reason)}. Sign in by hand.` : 'The login could not be read. Sign in by hand.', level: 'bad' };
    default: return { text: 'Connecting…', level: '' };
  }
}

// What a message of a console's page (bridge.js) makes of its phase; undefined for one that says nothing about it.
export const PHASES = {
  'rubban:waiting': 'waiting',
  'rubban:login-sent': 'signing-in',
  'rubban:authenticated': 'signed-in',
  'rubban:signed-out': 'signed-out',
  'rubban:login-failed': 'refused',
  'rubban:login-timeout': 'no-answer',
  'rubban:credentials-unavailable': 'unreadable',
};
