// Windowed rendering for long tables: which rows to put in the DOM for the part of the list that
// is on screen. Pure functions so they can be tested without a browser.

// Rows [start, end) covering the visible span (offset/height in pixels from the top of the list)
// plus `overscan` rows on each side. When nothing is visible (the list is hidden, detached or
// scrolled out of view) the nearest edge of the list is returned so there is always content.
export function windowRange({ count, rowHeight, offset, height, overscan = 10 }) {
  if (!(count > 0)) return [0, 0];
  const size = rowHeight > 0 ? rowHeight : 32;
  const first = Math.floor(offset / size);
  const last = Math.ceil((offset + Math.max(0, height)) / size);
  if (last <= 0) return [0, Math.min(count, Math.max(1, overscan * 2))];
  if (first >= count) return [Math.max(0, count - Math.max(1, overscan * 2)), count];
  return [Math.max(0, first - overscan), Math.min(count, last + overscan)];
}

// True when the rendered rows already include every visible row, so a scroll needs no work.
export function covers(rendered, visible) {
  const [start, end] = rendered; const [visibleStart, visibleEnd] = visible;
  return start <= visibleStart && visibleEnd <= end;
}

// Column plan for a table wider than its panel. `cells` are the header cells in order:
// { id, width (natural px), label (px the header text needs), min (px the content can live with,
//   e.g. a usage bar; default: its natural width), protect (name, status: keep whole), give (lower
//   gives way first; absent = never hidden), fixed (checkbox and menu cells) }.
// In order: while the columns would not fit even at their `min` (96px for a long text column
// without one), the column with the lowest `give` is hidden; then the rest narrow toward `min`, and
// only when nothing more may be hidden, toward their header widths. Last, the name narrows to
// 140px; the status never narrows (the table scrolls instead). Returns the ids to hide and the
// widths of the other cells.
export function planColumns(cells, available) {
  let kept = cells.map(cell => ({ ...cell, natural: cell.width }));
  const hide = [];
  const sum = list => list.reduce((total, cell) => total + cell.width, 0);
  const shrink = floorOf => {
    const over = sum(kept) - available;
    if (over <= 0) return;
    const room = kept.map(cell => Math.max(0, cell.width - floorOf(cell)));
    const total = room.reduce((a, b) => a + b, 0);
    const ratio = total ? Math.min(1, over / total) : 0;
    kept.forEach((cell, index) => { cell.width -= room[index] * ratio; });
  };
  const free = cell => !cell.protect && !cell.fixed;
  // What a free column can narrow to before anything is hidden: its `min`, else 96px for a long one.
  const minOf = cell => (free(cell) ? Math.min(cell.width, cell.min ?? (cell.width > 120 ? 96 : cell.width)) : cell.width);
  // Short columns (100px or less) stay whole: a pixel off shows as an ellipsis and saves nothing.
  const labelFloor = cell => (free(cell) && cell.width > 100 ? Math.min(cell.width, Math.max(cell.label || 0, 48)) : cell.width);
  if (sum(kept) <= available) {
    const target = kept.find(cell => cell.id === 'name') || kept.find(free) || kept[0];
    if (target) target.width += available - sum(kept);
    return { hide, widths: kept.map(cell => cell.width) };
  }
  const order = kept.filter(cell => free(cell) && Number.isFinite(cell.give)).sort((a, b) => a.give - b.give);
  for (const cell of order) {
    if (kept.reduce((total, c) => total + minOf(c), 0) <= available) break;
    kept = kept.filter(c => c !== cell); hide.push(cell.id);
  }
  shrink(minOf);
  shrink(labelFloor);
  shrink(cell => (cell.id === 'name' ? Math.min(cell.width, 140) : cell.width));
  // Whole pixels. A column that lost less than a pixel would only show an ellipsis: it keeps its
  // natural width and the widest narrowed column pays for it.
  const widths = kept.map(cell => (cell.natural - cell.width < 1 ? cell.natural : Math.floor(cell.width)));
  let over = widths.reduce((a, b) => a + b, 0) - available;
  while (over > 0) {
    let widest = -1;
    kept.forEach((cell, index) => { if (free(cell) && widths[index] < cell.natural && widths[index] > 48 && (widest < 0 || widths[index] > widths[widest])) widest = index; });
    if (widest < 0) break;
    const take = Math.min(over, widths[widest] - 48); widths[widest] -= take; over -= take;
  }
  // What rounding down freed goes to the name column.
  const nameAt = kept.findIndex(cell => cell.id === 'name');
  if (over < 0 && over > -kept.length && nameAt >= 0) widths[nameAt] -= over;
  return { hide, widths };
}

// The row a navigation key moves to from row `index` of `count`, `page` rows to a screen; null for
// any other key. ↑ ↓ move one row, PageUp PageDown a screen, Home End to the ends.
export function rowTarget(key, index, count, page = 10) {
  if (!(count > 0)) return null;
  const step = { ArrowDown: 1, ArrowUp: -1, PageDown: Math.max(1, page), PageUp: -Math.max(1, page) }[key];
  if (step !== undefined) return Math.max(0, Math.min(count - 1, index + step));
  if (key === 'Home') return 0;
  if (key === 'End') return count - 1;
  return null;
}
