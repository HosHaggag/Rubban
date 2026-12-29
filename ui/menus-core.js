// Right-click menus: where a menu goes and what it holds, from plain data. Nothing here knows which
// cluster is in front: every list is built for an object together with the cluster the object is in.
// menus.js puts them on the page.

// Where a menu opened at the pointer goes: its corner 2 px from the pointer, to the right and below, or
// to the left where the window ends. Without room below it opens above the pointer, a row's height away,
// as the end of a menu is where Delete is. It never lies over the pointer: in a window too low for
// both, it takes the larger side and scrolls inside (height).
const GAP = 2; const EDGE = 8; const ROW = 28;
export function placeMenu(point, size, viewport) {
  const right = point.x + GAP; const left = point.x - GAP - size.width;
  const x = right + size.width <= viewport.width - EDGE ? right : left >= EDGE ? left : Math.max(EDGE, viewport.width - EDGE - size.width);
  const below = viewport.height - EDGE - (point.y + GAP); const above = point.y - ROW - EDGE;
  if (size.height <= below) return { left: x, top: point.y + GAP };
  if (size.height <= above) return { left: x, top: point.y - ROW - size.height };
  return below >= above ? { left: x, top: point.y + GAP, height: below } : { left: x, top: EDGE, height: above };
}

// ---- Lists -----------------------------------------------------------------------------------------
// A column's menu. `column`: { title, sortable, sorted, hideable, resized, chooser }.
export const columnMenu = (column, act) => [
  column.title && { heading: column.title },
  column.sortable && { icon: '▴', label: 'Sort ascending', disabled: column.sorted === 'ascending', action: () => act.sort(false) },
  column.sortable && { icon: '▾', label: 'Sort descending', disabled: column.sorted === 'descending', action: () => act.sort(true) },
  '-',
  column.hideable && { icon: '⊘', label: 'Hide this column', action: act.hide },
  column.resized && { icon: '↔', label: 'Reset width', action: act.reset },
  column.chooser && { icon: '▦', label: 'Columns…', action: act.choose },
];
// The menu of a list where there is no row: `list` is { refresh, filtered, chooser }.
export const listMenu = (list, act) => [
  list.refresh && { icon: '↻', label: 'Refresh', action: act.refresh },
  list.filtered && { icon: '⌫', label: 'Clear filter', action: act.clear },
  list.chooser && { icon: '▦', label: 'Columns…', action: act.choose },
];
