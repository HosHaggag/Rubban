// Redrawing a part of a page while live data arrives, without taking away what the user is in the
// middle of: a node that is replaced by its twin, or taken out and put back, loses a click half made,
// the focus, selected text, a typed filter and an opened section.

// Puts exactly these nodes in the parent, in this order; the ones already there stay in the document.
export function placeNodes(parent, nodes) {
  const wanted = new Set(nodes);
  for (const child of [...parent.childNodes]) if (!wanted.has(child)) child.remove();
  nodes.forEach((node, index) => { const there = parent.childNodes[index]; if (there !== node) parent.insertBefore(node, there || null); });
}

// changed(part, shows): whether that part of the page shows something else than the last time it was
// asked. shows is anything JSON can write.
export function changeCheck() {
  const last = new Map();
  return (part, shows) => {
    const text = JSON.stringify(shows);
    if (last.get(part) === text) return false;
    last.set(part, text);
    return true;
  };
}

// Text that follows the clock or a count, written only when it is another one.
export function setText(node, text) { if (node.textContent !== text) node.textContent = text; }
