// The keyboard's place on the page. A menu, a dialog or a redraw takes the focus away from what had it,
// and live data may have replaced that node meanwhile: it is found again by what it stands for.

// What names the same row, cell, tab or sidebar entry after its list was drawn again.
const NAMES = ['key', 'focus', 'tab', 'name', 'id', 'column', 'section', 'resource', 'group', 'addon', 'session'];
const nameOf = node => { const data = node.dataset || {}; return NAMES.some(name => data[name]) ? JSON.stringify(NAMES.map(name => data[name] || '')) : ''; };
const CONTROLS = 'button, summary, a[href], input, select, textarea, [tabindex]';
const focusable = node => Boolean(node?.matches?.(CONTROLS)) && !node.disabled;
const wordsOf = node => `${node.tagName}|${node.getAttribute('aria-label') || node.textContent.trim()}`;

// Remembers where `node` is and answers a function that finds it: the node itself while it is on the page,
// else the one drawn in its place, or null.
export function spotOf(node) {
  if (!node) return () => null;
  const above = []; for (let at = node.parentElement; at; at = at.parentElement) above.push(at);
  const row = nameOf(node) ? node : above.find(nameOf);
  const name = row ? nameOf(row) : '';
  const inRow = row && row !== node ? [...row.querySelectorAll(CONTROLS)].indexOf(node) : -1;
  const words = wordsOf(node);
  return () => {
    if (node.isConnected) return node;
    const box = above.find(at => at.isConnected && !(row && at === row));
    if (!box) return null;
    if (name) {
      const again = [...box.querySelectorAll(NAMES.map(key => `[data-${key}]`).join())].find(at => nameOf(at) === name);
      return !again || row === node ? again || null : again.querySelectorAll(CONTROLS)[inRow] || again;
    }
    const alike = [...box.querySelectorAll(CONTROLS)].filter(at => wordsOf(at) === words);
    return alike.length === 1 ? alike[0] : null;
  };
}

// Remembers where the keyboard goes back to after a menu opened on `node`: that node, or what had the
// focus before when it cannot take it (a label chip, a map node's text). The answer puts the focus back
// and says whether it did.
export function returnTo(node, before = document.activeElement) {
  const spot = spotOf(focusable(node) || before === document.body ? node : before);
  return () => { const at = spot(); if (!focusable(at)) return false; at.focus({ preventScroll: true }); return true; };
}

// Draws a part of the page again and leaves the keyboard on what had it there; when its row is gone
// (Suppress, Close), on the row that took its place.
export function keepFocus(box, draw) {
  const focused = document.activeElement;
  if (!focused || focused === box || !box.contains(focused)) { draw(); return; }
  const rows = () => [...box.querySelectorAll('[data-key], [data-session]')];
  const spot = spotOf(focused); const row = focused.closest('[data-key], [data-session]'); const at = rows().indexOf(row);
  const inRow = row && row !== focused ? [...row.querySelectorAll(CONTROLS)].indexOf(focused) : -1;
  draw();
  if (box.contains(document.activeElement)) return;
  const next = () => { const left = at >= 0 ? rows() : []; const taken = left[Math.min(at, left.length - 1)]; return (inRow >= 0 && taken?.querySelectorAll(CONTROLS)[inRow]) || taken; };
  (spot() || next())?.focus({ preventScroll: true });
}
