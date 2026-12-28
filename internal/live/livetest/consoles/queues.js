// A stand-in for the RabbitMQ management console, written for the tests of embedded consoles. It
// keeps its login and refreshes its pages the way that console does, under the names it uses, so
// what Rubban does to keep a console in place is tested without a RabbitMQ:
//   - the login is in localStorage and counts only while a marker cookie the page set is there; when
//     the marker is missing at the next request the page forgets the login and loads itself again;
//   - the place is the part of the address after #, and a queue's page has a message box to type in;
//   - numbers are asked for again every second: an answer of 503 (or none) means "try again", any
//     other error stops the refresh for good, and after 200 of them the page loads itself again;
//   - at the start it compares the server's version with the one it knows and loads itself again when
//     they differ, which a failed answer does too;
//   - the sign-in form can be on screen before anything handles it (a late page), and sent by the
//     browser itself it puts the password into the address;
//   - #/users has a form with fields named like those of the sign-in form.
'use strict';
var timer = null;
var update_counter = 0;
var paused = 0;
var current = null; // the page on screen: { path, draw }
var asking = false;

const HOUR = 3600 * 1000;
const at = id => document.getElementById(id);
const stored = key => localStorage.getItem('queues.' + key);
const store = (key, value) => (value === null ? localStorage.removeItem('queues.' + key) : localStorage.setItem('queues.' + key, value));
const marker = () => document.cookie.split('; ').some(pair => pair === 'm=in');
const signedIn = () => stored('login') !== null && marker();
function forget() { store('login', null); document.cookie = 'm=; path=/; expires=' + new Date(0).toUTCString(); }

// One request that holds the page until it is answered, as the start of the real console does.
function askNow(path) {
  const request = new XMLHttpRequest();
  request.open('GET', 'api' + path, false);
  if (stored('login')) request.setRequestHeader('Authorization', 'Basic ' + stored('login'));
  try { request.send(); } catch { return null; }
  return request.status === 200 ? JSON.parse(request.responseText) : null;
}
function say(text) { const line = at('status'); if (line) line.textContent = text; }
function ask(path, done) {
  if (!signedIn()) { forget(); location.reload(); return; }
  if (asking) return;
  asking = true;
  fetch('api' + path, { headers: { Authorization: 'Basic ' + stored('login') } }).then(async response => {
    asking = false;
    if (response.ok) { done(await response.json()); say('Refreshed ' + new Date().toLocaleTimeString()); return; }
    if (response.status === 503) { say('No connection to the server. Trying again.'); return; }
    at('debug').textContent = 'The server answered ' + response.status;
    clearInterval(timer);
  }, () => { asking = false; say('No connection to the server. Trying again.'); });
}

function reset_timer() { clearInterval(timer); timer = setInterval(() => partial_update(), 1000); }
globalThis.pause_auto_refresh = () => { paused++; clearInterval(timer); };
globalThis.resume_auto_refresh = () => { paused--; if (!paused) reset_timer(); };
function full_refresh() { store('scroll', String(Math.round(scrollY))); location.reload(); }
function partial_update() {
  if (!current) return;
  if (update_counter >= 200) { update_counter = 0; full_refresh(); return; }
  ask(current.path, data => {
    update_counter++;
    at('scratch').innerHTML = current.draw(data);
    const now = document.querySelectorAll('#main .updatable');
    const next = document.querySelectorAll('#scratch .updatable');
    if (now.length !== next.length) full_refresh();
    now.forEach((node, index) => { node.textContent = next[index] ? next[index].textContent : ''; });
    at('scratch').innerHTML = '';
  });
}
function update() {
  clearInterval(timer);
  ask(current.path, data => {
    at('main').innerHTML = current.draw(data);
    if (stored('scroll')) { scrollTo(0, Number(stored('scroll'))); store('scroll', null); }
    reset_timer();
  });
}

const pages = [
  [/^#\/$/, () => ({ path: '/overview', draw: data => `<h1>Overview</h1><p>Messages: <b class="updatable">${data.messages}</b></p>` })],
  [/^#\/queues$/, () => ({ path: '/queues', draw: data => '<h1>Queues</h1>' + data.map(queue => `<p><a href="#/queues/%2F/${queue.name}">${queue.name}</a> <b class="updatable">${queue.messages}</b></p>`).join('') })],
  [/^#\/queues\/%2F\/([a-z.]+)$/, name => ({ path: '/queues/%2F/' + name, draw: data => `<h1>Queue ${data.name}</h1><p>Messages: <b class="updatable">${data.messages}</b></p>${data.consumers ? `<p>Consumers: <b class="updatable">${data.consumers}</b></p>` : ''}<form action="#/publish" method="post"><textarea name="payload" rows="4" cols="60"></textarea></form><div class="filler"></div>` })],
  [/^#\/users$/, () => ({ path: '/users', draw: data => `<h1>Users</h1><p>Known: <b class="updatable">${data.length}</b></p><h2>Add a user</h2><form action="#/users" method="put"><input type="text" name="username"><input type="password" name="password"><input type="submit" value="Add user"></form>` })],
];
function show() {
  if (!location.hash) { location.hash = '#/'; return; }
  for (const [route, page] of pages) {
    const match = route.exec(location.hash);
    if (match) { current = page(match[1]); scrollTo(0, 0); update(); return; }
  }
}

function drawSignIn() {
  at('outer').innerHTML = '<div id="login"><form action="#/login" method="put"><div id="login-status"></div><input type="text" name="username"><input type="password" name="password"><input type="submit" value="Log in"></form></div>';
}
function start() {
  const who = askNow('/whoami');
  if (!who) { forget(); at('login-status').textContent = 'Login failed'; return false; }
  at('outer').innerHTML = `<div id="logout"><form action="#/logout" method="put"><input type="submit" value="Log out"></form></div><nav><a href="#/">Overview</a> <a href="#/queues">Queues</a> <a href="#/users">Users</a></nav><span id="status"></span> <span id="who">${who.name}</span><div id="main"></div>`;
  addEventListener('hashchange', show);
  show();
  return true;
}
const forms = {
  '#/login': form => {
    store('login', btoa(form.username.value + ':' + form.password.value));
    document.cookie = 'm=in; path=/; expires=' + new Date(Date.now() + 8 * HOUR).toUTCString();
    start();
  },
  '#/logout': () => { forget(); location.href = '/'; },
  '#/users': form => { fetch('api/users', { method: 'PUT', body: form.username.value }); },
  '#/publish': () => {},
};
document.addEventListener('DOMContentLoaded', () => {
  const version = String(askNow('/version'));
  if (stored('version') !== version) { store('version', version); location.reload(); return; }
  drawSignIn();
  const listen = () => document.body.addEventListener('submit', event => {
    event.preventDefault();
    forms[event.target.getAttribute('action')]?.(event.target.elements);
  });
  // Whoever is quicker than a late page sends the form past it.
  const late = Number(document.body.dataset.late);
  if (late) setTimeout(listen, late); else listen();
  if (signedIn()) start();
});
