// A minimal browser for node --test: enough of document, window and fetch to import kit.js and the
// modules built on it, drive their action functions, and record every request they send.
// Not a DOM: elements keep children, listeners, attributes and a dialog's open state, nothing else.
class FakeNode {}
// One plain selector: a tag, #id, .class and [name="value"], alone or together. Any other matches nothing.
const SIMPLE = /^([a-z][\w-]*)?((?:#[\w-]+|\.[\w-]+|\[[\w-]+="[^"]*"\])*)$/i;
function matches(node, selector) {
  const [, tag, rest] = SIMPLE.exec(selector) || [];
  if (!tag && !rest) return false;
  if (tag && node.tagName !== tag.toUpperCase()) return false;
  return (rest.match(/#[\w-]+|\.[\w-]+|\[[^\]]*\]/g) || []).every(part => {
    if (part[0] === '#') return node.attributes.id === part.slice(1);
    if (part[0] === '.') return node.classList.contains(part.slice(1)) || node.className.split(/\s+/).includes(part.slice(1));
    const [, name, value] = /^\[([\w-]+)="(.*)"\]$/.exec(part);
    return node.attributes[name] === value;
  });
}
class FakeElement extends FakeNode {
  constructor(tag) {
    super();
    this.tagName = String(tag).toUpperCase(); this.children = []; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {};
    this.className = ''; this.textContent = ''; this.value = ''; this.open = false; this.parent = null; this.returnValue = '';
    // A textarea gives its text back with plain line ends, whatever it was filled with.
    if (this.tagName === 'TEXTAREA') { let text = ''; Object.defineProperty(this, 'value', { get: () => text, set: value => { text = String(value).replace(/\r\n?/g, '\n'); } }); }
    const classes = new Set();
    this.classList = { add: (...names) => names.forEach(name => classes.add(name)), remove: (...names) => names.forEach(name => classes.delete(name)), toggle: (name, on = !classes.has(name)) => { if (on) classes.add(name); else classes.delete(name); return on; }, contains: name => classes.has(name) };
  }
  append(...nodes) { for (const node of nodes) { if (node instanceof FakeElement) { node.parent = this; this.children.push(node); } } }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  prepend(...nodes) { this.append(...nodes); }
  insertBefore(node, before) { node.remove?.(); node.parent = this; const at = before ? this.children.indexOf(before) : this.children.length; this.children.splice(at, 0, node); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter(node => node !== this); this.parent = null; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  removeEventListener() {}
  dispatch(type, event = {}) { for (const fn of this.listeners[type] || []) fn({ preventDefault() {}, stopPropagation() {}, target: this, ...event }); }
  dispatchEvent(event) { this.dispatch(event.type); }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name] ?? null; }
  removeAttribute(name) { delete this.attributes[name]; }
  showModal() { this.open = true; }
  show() { this.open = true; }
  close(value) { if (value !== undefined) this.returnValue = value; this.open = false; this.dispatch('close'); }
  focus() {}
  blur() {}
  contains(node) { for (let at = node; at; at = at.parent) if (at === this) return true; return false; }
  closest() { return null; }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  querySelectorAll(selector) { return [...this.walk()].filter(node => matches(node, selector)); }
  getBoundingClientRect() { return { top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0 }; }
  get isConnected() { let at = this; while (at.parent) at = at.parent; return at.tagName === 'BODY'; }
  get firstElementChild() { return this.children[0] || null; }
  // The rows of a table or of a part of it; no layout, so nothing has a width.
  get rows() { return [...this.walk()].filter(node => node.tagName === 'TR'); }
  // Every element in the subtree, depth first.
  *walk() { for (const child of this.children) { yield child; yield* child.walk(); } }
}

// Installs the fake browser on globalThis; returns the request log and helpers.
export function installFakeBrowser() {
  const body = new FakeElement('body');
  const byId = new Map();
  // The page's elements appear when they are asked for by id; "#id rest" looks inside one.
  const INSIDE = { '#action-content': '#action-dialog' };
  const elementFor = selector => {
    if (!selector.startsWith('#')) return null;
    const [id, ...inside] = selector.split(' ');
    if (inside.length) return elementFor(id).querySelector(inside.join(' '));
    if (!byId.has(id)) { const node = new FakeElement('div'); (INSIDE[id] ? elementFor(INSIDE[id]) : body).append(node); byId.set(id, node); }
    return byId.get(id);
  };
  const requests = [];
  let respond = () => ({});
  globalThis.Node = FakeNode;
  globalThis.document = {
    body, activeElement: body, documentElement: new FakeElement('html'),
    createElement: tag => new FakeElement(tag),
    createElementNS: (namespace, tag) => new FakeElement(tag),
    createTextNode: text => Object.assign(new FakeElement('#text'), { textContent: String(text) }),
    querySelector: selector => elementFor(selector),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  globalThis.window = { addEventListener() {}, removeEventListener() {}, innerWidth: 1440, innerHeight: 900 };
  globalThis.location = { origin: 'http://127.0.0.1:1', protocol: 'http:' };
  globalThis.requestAnimationFrame = fn => setTimeout(fn, 0);
  // The page's long timers (a toast's end, a cache's) do not keep a finished test waiting.
  const setTimer = globalThis.setTimeout;
  globalThis.setTimeout = (fn, ms, ...args) => { const timer = setTimer(fn, ms, ...args); if (ms >= 1000) timer.unref(); return timer; };
  // A form's fields as it would send them: those with a name that are not disabled.
  globalThis.FormData = class extends Map { constructor(form) { super([...form.walk()].filter(node => node.attributes.name && !node.disabled).map(node => [node.attributes.name, node.value])); } get(name) { return super.get(name) ?? null; } };
  globalThis.localStorage = { getItem: () => null, setItem() {}, removeItem() {} };
  globalThis.fetch = async (url, init = {}) => {
    const parsed = new URL(url);
    const request = { method: init.method || 'GET', path: parsed.pathname, query: Object.fromEntries(parsed.searchParams), body: init.body ? JSON.parse(init.body) : undefined };
    requests.push(request);
    try {
      const answer = respond(request) ?? {};
      return { ok: true, status: 200, json: async () => answer };
    } catch (error) {
      // An answer thrown with a status is what the server refuses with.
      if (!error.status) throw error;
      return { ok: false, status: error.status, json: async () => ({ error: error.message, code: error.code }) };
    }
  };
  // The named fields of a form, as makeForm reads them.
  globalThis.FormData = class extends Map { constructor(form) { super([...form.walk()].filter(node => node.attributes.name).map(node => [node.attributes.name, node.value])); } };
  return {
    requests, body,
    respondWith(fn) { respond = fn; },
    // The dialogs open right now (the production guard is appended to body).
    openDialogs: () => [...body.walk()].filter(node => node.tagName === 'DIALOG' && node.open),
    writes: () => requests.filter(request => request.method !== 'GET'),
  };
}
