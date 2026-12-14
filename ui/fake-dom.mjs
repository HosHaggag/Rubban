// A minimal browser for node --test: enough of document, window and fetch to import kit.js and the
// modules built on it, drive their action functions, and record every request they send.
// Not a DOM: elements keep children, listeners, attributes and a dialog's open state, nothing else.
class FakeNode {}
class FakeElement extends FakeNode {
  constructor(tag) {
    super();
    this.tagName = String(tag).toUpperCase(); this.children = []; this.listeners = {}; this.attributes = {}; this.dataset = {}; this.style = {};
    this.className = ''; this.textContent = ''; this.value = ''; this.open = false; this.parent = null; this.returnValue = '';
    const classes = new Set();
    this.classList = { add: (...names) => names.forEach(name => classes.add(name)), remove: (...names) => names.forEach(name => classes.delete(name)), toggle: (name, on = !classes.has(name)) => { if (on) classes.add(name); else classes.delete(name); return on; }, contains: name => classes.has(name) };
  }
  append(...nodes) { for (const node of nodes) { if (node instanceof FakeElement) { node.parent = this; this.children.push(node); } } }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  prepend(...nodes) { this.append(...nodes); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter(node => node !== this); this.parent = null; }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  removeEventListener() {}
  dispatch(type, event = {}) { for (const fn of this.listeners[type] || []) fn({ preventDefault() {}, stopPropagation() {}, target: this, ...event }); }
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
  querySelector() { return null; }
  querySelectorAll() { return []; }
  getBoundingClientRect() { return { top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0 }; }
  get isConnected() { return Boolean(this.parent); }
  get firstElementChild() { return this.children[0] || null; }
  // Every element in the subtree, depth first.
  *walk() { for (const child of this.children) { yield child; yield* child.walk(); } }
}

// Installs the fake browser on globalThis; returns the request log and helpers.
export function installFakeBrowser() {
  const body = new FakeElement('body');
  const byId = new Map();
  const elementFor = selector => {
    if (!selector.startsWith('#')) return null;
    if (!byId.has(selector)) { const node = new FakeElement('div'); body.append(node); byId.set(selector, node); }
    return byId.get(selector);
  };
  const requests = [];
  let respond = () => ({});
  globalThis.Node = FakeNode;
  globalThis.document = {
    body, activeElement: body,
    createElement: tag => new FakeElement(tag),
    createTextNode: text => Object.assign(new FakeElement('#text'), { textContent: String(text) }),
    querySelector: selector => elementFor(selector),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  globalThis.window = { addEventListener() {}, removeEventListener() {}, innerWidth: 1440, innerHeight: 900 };
  globalThis.location = { origin: 'http://127.0.0.1:1', protocol: 'http:' };
  globalThis.requestAnimationFrame = fn => setTimeout(fn, 0);
  globalThis.localStorage = { getItem: () => null, setItem() {}, removeItem() {} };
  globalThis.fetch = async (url, init = {}) => {
    const parsed = new URL(url);
    const request = { method: init.method || 'GET', path: parsed.pathname, query: Object.fromEntries(parsed.searchParams), body: init.body ? JSON.parse(init.body) : undefined };
    requests.push(request);
    const answer = respond(request) ?? {};
    return { ok: true, status: 200, json: async () => answer };
  };
  return {
    requests, body,
    respondWith(fn) { respond = fn; },
    // The dialogs open right now (the production guard is appended to body).
    openDialogs: () => [...body.walk()].filter(node => node.tagName === 'DIALOG' && node.open),
    writes: () => requests.filter(request => request.method !== 'GET'),
  };
}
