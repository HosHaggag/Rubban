import test from 'node:test';
import assert from 'node:assert/strict';
import { sidebarFolded, setupSidebar, dockHeight } from './small.js';

test('a narrow window folds the sidebar whatever was chosen, any other shows the choice', () => {
  assert.equal(sidebarFolded({ narrow: false, opened: false, stored: false }), false);
  assert.equal(sidebarFolded({ narrow: false, opened: false, stored: true }), true);
  assert.equal(sidebarFolded({ narrow: true, opened: false, stored: false }), true, 'folded by the window');
  assert.equal(sidebarFolded({ narrow: true, opened: true, stored: true }), false, 'opened there');
});

// Just enough of a page: nodes that know what they are in, and listeners that can be fired.
class Node {
  constructor(name, parent) { this.name = name; this.parent = parent; this.heard = {}; this.classes = new Set(); this.attributes = {}; this.classList = { toggle: (value, on) => (on ? this.classes.add(value) : this.classes.delete(value)) }; }
  addEventListener(type, fn) { (this.heard[type] ||= []).push(fn); }
  fire(type, event = {}) { const sent = { target: this, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...event }; for (const fn of this.heard[type] || []) fn(sent); return sent; }
  setAttribute(name, value) { this.attributes[name] = value; }
  contains(node) { for (let at = node; at; at = at.parent) if (at === this) return true; return false; }
  // A selector list names nodes here: ".nav-item:not(.nav-group), .rail-button" is a list of names.
  closest(list) { for (let at = this; at; at = at.parent) if (list.split(', ').includes(at.name)) return at; return null; }
  querySelector(selector) { return this.inside?.[selector] || null; }
  focus() { this.page.activeElement = this; }
}
function sidebarOn({ narrow, stored = false }) {
  const doc = new Node('document'); doc.body = new Node('body'); const media = new Node('media'); media.matches = narrow;
  const at = (name, parent) => Object.assign(new Node(name, parent), { page: doc });
  const app = at('#app'); const sidebar = at('.sidebar', app); const main = at('#main', app); const toggle = at('#sidebar-toggle', app);
  const entry = at('.nav-item:not(.nav-group)', sidebar); const group = at('.nav-item.nav-group', sidebar);
  sidebar.inside = { '.nav-item': entry }; doc.activeElement = doc.body;
  const writes = []; let choice = stored;
  const bar = setupSidebar({ app, sidebar, toggle, main, media, doc, read: () => choice, write: value => { choice = value; writes.push(value); } });
  const resize = value => { media.matches = value; media.fire('change'); };
  return { ...bar, doc, main, toggle, sidebar, entry, group, writes, resize, folded: () => app.classes.has('sidebar-collapsed'), expanded: () => toggle.attributes['aria-expanded'] };
}

test('the button and Ctrl+B in a wide window change what is remembered', () => {
  const page = sidebarOn({ narrow: false });
  assert.equal(page.folded(), false); assert.deepEqual(page.writes, [], 'drawing it is not a choice');
  page.toggle.fire('click');
  assert.equal(page.folded(), true); assert.equal(page.expanded(), 'false');
  page.flip();
  assert.equal(page.folded(), false); assert.deepEqual(page.writes, [true, false]);
});

test('in a narrow window it starts folded, opens over the page and remembers nothing', () => {
  const page = sidebarOn({ narrow: true, stored: false });
  assert.equal(page.folded(), true);
  page.flip();
  assert.equal(page.folded(), false); assert.equal(page.doc.activeElement, page.entry, 'the keyboard is in the sidebar');
  page.flip();
  assert.equal(page.folded(), true); assert.equal(page.doc.activeElement, page.toggle, 'and back on the button');
  assert.deepEqual(page.writes, []);
});

test('it folds again on a choice, a click beside it and Escape, not on a group heading', () => {
  const page = sidebarOn({ narrow: true });
  page.flip(); page.sidebar.fire('click', { target: page.group });
  assert.equal(page.folded(), false, 'opening a group is not a choice');
  page.sidebar.fire('click', { target: page.entry });
  assert.equal(page.folded(), true); assert.equal(page.doc.activeElement, page.main, 'the keyboard follows to the page');
  page.flip(); page.sidebar.fire('auxclick', { target: page.entry, button: 2 });
  assert.equal(page.folded(), false, 'a right click opens a menu there');
  page.sidebar.fire('auxclick', { target: page.entry, button: 1 });
  assert.equal(page.folded(), true, 'a middle click opens the entry in a new tab');
  page.flip(); page.doc.fire('pointerdown', { target: page.toggle });
  assert.equal(page.folded(), false, 'the button folds it with its own click');
  page.doc.fire('pointerdown', { target: page.main });
  assert.equal(page.folded(), true);
  page.flip();
  assert.equal(page.doc.fire('keydown', { target: page.entry, key: 'Escape' }).defaultPrevented, true, 'nothing behind it closes too');
  assert.equal(page.folded(), true); assert.equal(page.doc.activeElement, page.toggle);
  assert.equal(page.doc.fire('keydown', { target: page.main, key: 'Escape' }).defaultPrevented, false, 'folded, Escape is for others');
});

test('Escape in the filter clears it first, and closes a menu before the sidebar', () => {
  const page = sidebarOn({ narrow: true });
  page.flip();
  page.doc.fire('keydown', { target: Object.assign(page.entry, { type: 'search', value: 'pod' }), key: 'Escape' });
  assert.equal(page.folded(), false);
  page.doc.fire('keydown', { target: page.group, key: 'Escape', defaultPrevented: true });
  assert.equal(page.folded(), false);
});

test('made wider, the window shows what was chosen; made narrow again it folds', () => {
  const page = sidebarOn({ narrow: true, stored: false });
  page.flip(); page.resize(false);
  assert.equal(page.folded(), false);
  page.resize(true);
  assert.equal(page.folded(), true); assert.deepEqual(page.writes, []);
  const kept = sidebarOn({ narrow: true, stored: true });
  kept.flip(); kept.resize(false);
  assert.equal(kept.folded(), true, 'folded in a wide window before, and still');
});

test('/ unfolds it to reach the filter: for the moment in a narrow window, for good in a wide one', () => {
  const narrow = sidebarOn({ narrow: true });
  narrow.unfold(); assert.equal(narrow.folded(), false); assert.deepEqual(narrow.writes, []);
  const wide = sidebarOn({ narrow: false, stored: true });
  wide.unfold(); wide.unfold();
  assert.equal(wide.folded(), false); assert.deepEqual(wide.writes, [false]);
});

test('the tour opens it for what is in it and folds it for the rest', () => {
  const page = sidebarOn({ narrow: true });
  page.revealFor(page.entry); assert.equal(page.folded(), false);
  page.revealFor(page.main); assert.equal(page.folded(), true);
  page.revealFor(page.entry); page.revealFor(null); assert.equal(page.folded(), true);
  const wide = sidebarOn({ narrow: false, stored: true });
  wide.revealFor(wide.entry); assert.equal(wide.folded(), false, 'also in a wide window where it is folded');
  wide.revealFor(null); assert.equal(wide.folded(), true); assert.deepEqual(wide.writes, [], 'and the choice stays');
});

test('the dock keeps the height it was given where there is room and leaves the page its own in a low window', () => {
  const bars = 46 + 34 + 26;
  const height = (windowHeight, wanted) => dockHeight({ wanted, page: windowHeight - bars, windowHeight });
  assert.equal(height(900, 300), 300); assert.equal(height(900, 800), 740, 'as before: 160 stay free'); assert.equal(height(700, 500), 500);
  assert.equal(height(600, 300), 296, '60 % of the 494 the two share');
  assert.equal(height(560, 300), 272);
  for (const low of [699, 660, 620, 600, 560, 520, 480]) {
    const page = low - bars; const dock = height(low, 1000);
    assert.ok(dock <= page * 0.6 && page - dock >= 180, `${low}: ${dock} of ${page}`);
  }
  assert.equal(height(560, 120), 150, 'never lower than its own bar and a few lines');
  assert.equal(height(420, 300), 150);
});
