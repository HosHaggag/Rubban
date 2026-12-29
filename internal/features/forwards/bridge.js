// Rubban's part of a console's page. The proxy puts it in front of the page's own scripts, called
// with the console's settings (embedBridge). It
//   - keeps the console's cookies apart from those of the other consoles;
//   - signs in when, and only when, the console shows its sign-in form;
//   - tells the Rubban window where the console is, and brings it back there after a sign-in;
//   - lets a product's page rest while it is not on screen (pageScript).
// It talks to the Rubban window only, by messages checked by origin and source. The login comes from
// the proxy (/__rubban/login) and never gets into an address.
(function rubbanBridge(settings) {
  'use strict';
  const { parents, token, cookies, login, pageScript } = settings;

  // ---- Cookies -------------------------------------------------------------------------------
  // Every console is on 127.0.0.1, where all ports share one cookie jar. The proxy gives this
  // console's cookies a prefix there and takes it off again; its scripts get the same here. It is for
  // pages that mean no harm: one that looks for the jar finds it.
  const jar = Object.getOwnPropertyDescriptor(Document.prototype, 'cookie') || Object.getOwnPropertyDescriptor(HTMLDocument.prototype, 'cookie');
  Object.defineProperty(document, 'cookie', {
    configurable: true,
    enumerable: true,
    get: () => jar.get.call(document).split('; ').filter(pair => pair.startsWith(cookies)).map(pair => pair.slice(cookies.length)).join('; '),
    set(text) {
      const [pair, ...attributes] = String(text).split(';');
      const kept = attributes.map(attribute => attribute.trim()).filter(attribute => !/^(domain|secure|partitioned)\b/i.test(attribute))
        .map(attribute => (/^samesite\s*=\s*none$/i.test(attribute) ? 'SameSite=Lax' : attribute));
      jar.set.call(document, [cookies + pair.trim(), ...kept].join('; '));
    },
  });
  // The other way to the same jar; a page that does not find it uses document.cookie.
  if (window.cookieStore) Object.defineProperty(window, 'cookieStore', { configurable: true, value: undefined });

  // Opened as a page of its own, or in a frame inside the console's page: no Rubban window around it.
  if (window.parent === window || window.parent !== window.top) return;

  const ancestor = location.ancestorOrigins?.[0];
  const say = (type, data) => { for (const origin of parents.includes(ancestor) ? [ancestor] : parents) window.parent.postMessage({ type, ...data }, origin); };

  // ---- The tunnel ----------------------------------------------------------------------------
  // Whether the console answers through the proxy now; lost is how many milliseconds ago a request
  // last did not get through, -1 for never.
  const alive = async () => {
    try { const response = await fetch('/__rubban/alive', { cache: 'no-store' }); return { ok: response.ok, lost: Number((await response.json()).lost) }; } catch { return { ok: false, lost: 0 }; }
  };
  const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
  async function answering() { while (!(await alive()).ok) await pause(2000); }

  // Rubban's own page in place of the console's, while the console does not answer (embedWaitingPage).
  const waiting = document.currentScript?.dataset.waiting;
  if (waiting) {
    say('rubban:waiting');
    pause(2000).then(answering).then(() => { if (waiting === 'reload') location.reload(); else location.replace(location.pathname + location.search); });
    return;
  }

  // ---- Messages ------------------------------------------------------------------------------
  let connected = 0; // when Rubban said where the console should be
  let wanted = '';
  window.addEventListener('message', event => {
    if (event.source !== window.parent || !parents.includes(event.origin)) return;
    const { type, place, fresh, shown } = event.data || {};
    if (type === 'rubban:connect') {
      wanted = localPlace(place);
      if (fresh) memory.forget(); // the user asked for this load: what came before does not count
      connected = Date.now();
      look();
    } else if (type === 'rubban:shown') rest?.(!shown);
  });

  // ---- Where the console is ------------------------------------------------------------------
  const here = () => location.pathname + location.search + location.hash;
  // A place of this console, "" for anything else (another host, a script address).
  function localPlace(place) {
    if (typeof place !== 'string' || !place.startsWith('/')) return '';
    try { const url = new URL(place, location.origin); return url.origin === location.origin ? url.pathname + url.search + url.hash : ''; } catch { return ''; }
  }
  let told = '';
  // The page with the sign-in form is not a place to come back to: only what is behind it is told.
  function tellPlace() {
    if ((login && phase !== 'rubban:authenticated') || told === here()) return;
    told = wanted = here();
    say('rubban:place', { place: told });
  }
  for (const name of ['pushState', 'replaceState']) {
    const original = history[name];
    history[name] = function (...args) { const result = original.apply(this, args); tellPlace(); return result; };
  }
  for (const type of ['hashchange', 'popstate', 'load']) window.addEventListener(type, tellPlace);

  // ---- Signing in ----------------------------------------------------------------------------
  const PAUSE = 30000; // one sign-in in this time, across page loads
  const PATIENCE = 20000; // a sign-in that led nowhere in this time is given up
  const REFUSED = 600000; // a refused login is not sent again in this time
  const KEY = '__rubban.sign-in';
  const USER = '__rubban.user';
  // What the last sign-in of this tab led to: { at, state, place, tries, byHand }. state is 'sent',
  // 'in', 'refused', 'leaving' (the way out was just clicked) or 'left'. The user's name is kept
  // longer, for Rubban's status line.
  const memory = {
    get() { try { return JSON.parse(sessionStorage.getItem(KEY)) || {}; } catch { return {}; } },
    note(change) { try { sessionStorage.setItem(KEY, JSON.stringify({ ...memory.get(), ...change })); } catch { /* No storage: this document still signs in only once. */ } },
    forget() { try { sessionStorage.removeItem(KEY); } catch { /* Nothing was kept. */ } },
    get user() { try { return localStorage.getItem(USER) || ''; } catch { return ''; } },
    set user(name) { try { localStorage.setItem(USER, name); } catch { /* The status line does without the name. */ } },
  };
  let phase = ''; // what this document last told Rubban
  let attempt = null; // the sign-in this document waits for, or is through with: { at, over, back }
  let busy = false; // asking the proxy
  let unheard = 0; // sign-ins of this document that never reached the console
  let looking = 0; let lookAt = 0;
  const one = selector => { try { return selector ? document.querySelector(selector) : null; } catch { return null; } };
  const signedIn = () => Boolean(one(login.signedIn));
  function tell(type, data) { if (phase !== type) { phase = type; say(type, data); } }
  function lookIn(ms) {
    const at = Date.now() + ms;
    if (looking && lookAt <= at) return;
    clearTimeout(looking);
    lookAt = at;
    looking = setTimeout(() => { looking = 0; look(); }, ms);
  }

  // The fields of the sign-in form on screen and the <form> around them. A page behind the sign-in
  // can have fields of the same names (RabbitMQ's "Add a user"), so none count once signed in.
  function signInForm() {
    if (signedIn()) return null;
    const password = one(login.password);
    const user = one(login.user);
    return password && (user || !login.user) ? { user, password, form: password.form } : null;
  }
  // Whether the console itself says the login was refused.
  function refused() {
    const message = one(login.failed);
    return Boolean(message) && (!login.failedText || new RegExp(login.failedText, 'i').test(message.textContent));
  }

  // Runs after every change of the page: is it signed in, does it show its sign-in form, or neither yet?
  function look() {
    if (!login || !connected || busy) return;
    if (signedIn()) { arrived(); return; }
    if (attempt) { if (!attempt.over) outcome(); return; }
    if (!signInForm()) {
      // Neither signed in nor asked to: a page this console's settings do not know.
      if (Date.now() - connected < PATIENCE) lookIn(PATIENCE); else if (!phase) tell('rubban:login-timeout');
      return;
    }
    if (phase === 'rubban:authenticated') phase = '';
    const last = memory.get();
    const since = Date.now() - (last.at || 0);
    // Whoever signs out by hand wants to be signed out.
    if (last.state === 'left' || (last.state === 'leaving' && since < PATIENCE)) { memory.note({ state: 'left' }); tell('rubban:signed-out'); return; }
    if (last.state === 'sent' && last.byHand) { attempt = { over: true }; return; }
    if (last.state === 'refused' && since < REFUSED) { attempt = { over: true }; tell('rubban:login-failed'); return; }
    // A posted form that leads back to the form: the console said no.
    if (last.state === 'sent' && !login.script && since < PAUSE && (!login.failed || refused())) { attempt = { at: last.at, back: true }; outcome(); return; }
    if (last.state === 'sent' && last.tries >= 3) { attempt = { over: true }; tell('rubban:login-timeout'); return; }
    if (since < PAUSE) { tell('rubban:signed-out'); lookIn(PAUSE - since); return; }
    signIn(last);
  }

  function arrived() {
    attempt = null;
    if (phase === 'rubban:authenticated') return;
    const last = memory.get();
    const back = last.state === 'sent' && Date.now() - last.at < 2 * PAUSE ? localPlace(last.place) : '';
    memory.note({ state: 'in', tries: 0, place: '', byHand: false });
    tell('rubban:authenticated', { user: memory.user });
    // Many consoles lead to their start page after a sign-in, whatever was asked for.
    if (back && back !== '/' && back !== here()) location.replace(back); else tellPlace();
  }

  // What the sign-in led to, while the page is not signed in yet.
  async function outcome() {
    if (!attempt.back && !refused()) {
      if (Date.now() - attempt.at < PATIENCE) { lookIn(250); return; }
      attempt.over = true;
      tell('rubban:login-timeout');
      return;
    }
    // "Login failed" is also what a page says whose question never reached its server.
    busy = true;
    const answer = await alive();
    const lost = !answer.ok || (answer.lost >= 0 && answer.lost <= Date.now() - attempt.at);
    if (lost) { tell('rubban:waiting'); await pause(2000); await answering(); }
    busy = false;
    if (lost && ++unheard < 5) { attempt = null; memory.note({ at: 0, state: '' }); look(); return; }
    attempt.over = true;
    memory.note({ state: lost ? '' : 'refused' });
    tell(lost ? 'rubban:login-timeout' : 'rubban:login-failed');
  }

  async function signIn(last) {
    busy = true;
    memory.note({ at: Date.now(), state: 'sent', tries: (last.tries || 0) + 1, byHand: false, place: wanted });
    let data = null;
    try {
      const response = await fetch('/__rubban/login', { headers: { 'X-Rubban-Embed-Token': token }, cache: 'no-store' });
      if (response.ok) data = await response.json();
    } catch { /* The same as an answer without a login. */ }
    busy = false;
    if (!data) { memory.note({ at: 0, state: '', tries: last.tries || 0 }); attempt = { over: true }; tell('rubban:credentials-unavailable'); return; }
    if (!signInForm()) { memory.note({ at: 0, state: '' }); lookIn(0); return; } // the page went on without it
    attempt = { at: Date.now(), over: false };
    tell('rubban:login-sent', { user: String(data.username ?? '') });
    send(data);
    lookIn(250);
  }

  const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
  function fill(input, value) {
    if (!input) return;
    // As if typed: past a setter the page's library put on the field, then the events it listens for.
    setValue.call(input, String(value ?? ''));
    for (const type of ['input', 'change']) input.dispatchEvent(new Event(type, { bubbles: true }));
  }

  // Fills the form and sends it. A form that the page's own script handles is on screen before that
  // script listens; the browser would then send it itself, with the login in the address. Such a form
  // is never left to the browser: it is offered to the page until the page takes it.
  let untaken = false;
  function send(data) {
    const found = signInForm();
    if (!found || !attempt || attempt.over) return;
    const message = one(login.failed);
    if (message && refused()) message.textContent = ''; // an old message is no answer to this sign-in
    fill(found.user, data.username);
    fill(found.password, data.password);
    const button = one(login.submit) || found.form?.querySelector('button[type="submit"], input[type="submit"], button:not([type])') || null;
    if (!login.script && found.form?.method === 'post') { if (button) button.click(); else found.form.requestSubmit(); return; }
    untaken = false;
    let taken = true;
    if (found.form && !login.submit) taken = !found.form.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true, submitter: button }));
    else button?.click();
    if ((!taken || untaken) && Date.now() - attempt.at < PATIENCE) setTimeout(() => send(data), 150);
  }

  if (login) {
    window.addEventListener('submit', event => {
      const found = signInForm();
      if (!found || event.target !== found.form) return;
      if (found.user?.value) memory.user = found.user.value;
      if (attempt && !attempt.over) return; // Rubban's own
      attempt = { over: true };
      memory.note({ at: Date.now(), state: 'sent', byHand: true, place: wanted });
    }, true);
    // What the page's script did not take ends here, whoever sent it.
    if (login.script) window.addEventListener('submit', event => {
      if (event.defaultPrevented || event.target !== signInForm()?.form) return;
      event.preventDefault();
      untaken = true;
    });
    // The element that is there only once signed in is, in most consoles, the way out.
    window.addEventListener('click', event => {
      const way = one(login.signedIn);
      if (event.isTrusted && way?.contains(event.target)) memory.note({ at: Date.now(), state: 'leaving' });
    }, true);
    new MutationObserver(() => lookIn(50)).observe(document, { childList: true, subtree: true, characterData: true });
    window.addEventListener('load', () => lookIn(0));
    // Should Rubban not answer, the console still signs in; it only has no place to go back to.
    setTimeout(() => { if (!connected) { connected = Date.now(); look(); } }, 3000);
  }

  // ---- What only one product's page needs ----------------------------------------------------
  const rest = pageScript === 'rabbitmq' ? rabbitmq() : null; // told whether the console is off screen
  // RabbitMQ's page asks for its numbers every few seconds and loads itself again after 200 times
  // (17 minutes), which drops what was typed. Off screen it rests, by its own switch. On screen, or
  // with something typed, the reload waits until neither is so. The functions are globals of the page.
  function rabbitmq() {
    let hidden = false;
    let resting = false;
    let owed = false; // the reload that waits
    let reload = null;
    const fields = new Set();
    const typed = () => { for (const field of fields) if (!field.isConnected) fields.delete(field); return [...fields].some(field => field.value); };
    document.addEventListener('input', event => { if (event.isTrusted && /^(INPUT|TEXTAREA)$/.test(event.target.tagName)) fields.add(event.target); }, true);
    function apply() {
      if (hidden && owed && !typed()) { reload(); return; }
      if (hidden !== resting && typeof window.pause_auto_refresh === 'function') {
        resting = hidden;
        if (resting) window.pause_auto_refresh();
        else { window.resume_auto_refresh(); window.partial_update?.(); }
      }
    }
    document.addEventListener('DOMContentLoaded', () => {
      if (typeof window.full_refresh !== 'function') return;
      reload = window.full_refresh;
      window.full_refresh = () => {
        // A button of the page asks for it, or nobody would notice.
        if (window.event?.type === 'submit' || (hidden && !typed())) { reload(); return; }
        window.update_counter = 0;
        const parts = document.querySelector('#scratch');
        if (!parts?.hasChildNodes()) { owed = true; return; }
        // A refresh found other parts than those on screen, and would now put the new ones into the
        // old ones' places: draw the page again without loading it, or leave it while something is typed.
        parts.replaceChildren();
        if (!typed()) setTimeout(() => window.update?.(), 0);
        throw new Error('Rubban keeps this page: it is drawn again, not loaded again');
      };
      // A request under way when the page went to rest starts the timer again as it ends.
      const start = window.reset_timer;
      if (typeof start === 'function') window.reset_timer = () => { if (!resting) start(); };
      apply();
    });
    return value => { hidden = value; apply(); };
  }

  say('rubban:ready');
})
