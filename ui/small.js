// The page in a small window: when the sidebar folds by itself, and how much room the log dock may
// take. small.css has the rest; both use the same sizes.

// As wide as this or less, the sidebar would leave a list half of the window.
export const NARROW = '(max-width: 760px)';

// What in the sidebar takes the user somewhere else. A group's heading only opens the group.
const ENTRY = '.nav-item:not(.nav-group), .rail-button, .favorite-context, .context-switcher';

// The sidebar is folded in a narrow window, and in any other as the user left it, unless it was opened
// for the moment.
export const sidebarFolded = ({ narrow, opened, stored }) => !opened && (narrow || Boolean(stored));

// The one place that draws the sidebar. In a narrow window it opens over the page, and folds again on
// a choice, a click beside it or Escape; that is never remembered. read and write are the choice made
// in a wide window. Returns { flip, unfold, revealFor }: revealFor(node) opens it while something in it
// is pointed at (the tour) and puts it back for anything else.
export function setupSidebar({ app, sidebar, toggle, main, read, write, media = window.matchMedia(NARROW), doc = document }) {
  let opened = false;
  const over = () => media.matches && opened;
  const folded = () => sidebarFolded({ narrow: media.matches, opened, stored: read() });
  const draw = () => {
    app.classList.toggle('sidebar-collapsed', folded());
    toggle.setAttribute('aria-expanded', String(!folded()));
  };
  const open = value => { opened = value; draw(); };
  const flip = () => {
    if (!media.matches) { write(!folded()); open(false); return; }
    open(!opened);
    // The sidebar comes before the button in the page: without this, Tab would move away from it.
    if (opened) (sidebar.querySelector('.nav-item[aria-current]') || sidebar.querySelector('.nav-item'))?.focus(); else toggle.focus();
  };
  toggle.addEventListener('click', flip);
  const choose = event => {
    if (!over() || !event.target.closest?.(ENTRY)) return;
    // The entry just used is about to be hidden, and the keyboard with it.
    const lost = sidebar.contains(doc.activeElement) || doc.activeElement === doc.body;
    open(false);
    if (lost) main.focus({ preventScroll: true });
  };
  sidebar.addEventListener('click', choose);
  sidebar.addEventListener('auxclick', event => { if (event.button === 1) choose(event); });
  doc.addEventListener('pointerdown', event => {
    if (!over() || sidebar.contains(event.target) || toggle.contains(event.target)) return;
    if (!event.target.closest?.('dialog, .popup-menu, .tour-card, .tour-backdrop, #toast-region')) open(false);
  }, { capture: true });
  doc.addEventListener('keydown', event => {
    if (event.key !== 'Escape' || !over() || event.defaultPrevented || doc.querySelector('dialog[open]')) return;
    if (event.target.type === 'search' && event.target.value) return; // the first Escape clears the filter
    event.preventDefault(); open(false); toggle.focus();
  });
  // A window made wider shows the sidebar as it was left there; made narrow, it starts folded.
  media.addEventListener('change', () => open(false));
  draw();
  const unfold = () => { if (media.matches) open(true); else if (folded()) { write(false); open(false); } };
  return { flip, unfold, revealFor: node => open(Boolean(node && sidebar.contains(node))) };
}

const DOCK_MIN = 150; // style.css has the same
// The height of the log dock: what the user gave it, as far as the window has room. page is what the
// dock and the page share. In a low window the dock takes at most 60 % of that and leaves the page 180.
export function dockHeight({ wanted, page, windowHeight }) {
  const most = windowHeight < 700 ? Math.min(page * 0.6, page - 180) : windowHeight - 160;
  return Math.floor(Math.max(DOCK_MIN, Math.min(most, wanted)));
}
