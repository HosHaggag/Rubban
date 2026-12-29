// Bottom dock with tabbed sessions: pod/workload logs and terminals (pod exec, attach, node
// shell, local shell). Each tab keeps its own socket; the dock is resizable and remembers height.
import { $, el, button, toast, task, socketURL, readStore, writeStore, download, popupMenu, popup, closeMenus, keepFocus, state, hooks } from './kit.js';
import { currentTheme, onThemeChange } from './theme.js';
import { chunkAt, cutLines, CHUNK_APPEND_LIMIT, podOf, parseFilter, passes, readableJson, parseSince, parseInstant, findLineAt, createPodColors, splitLines, parseAnsi, ANSI_STYLES, renderLines, shownText, kubectlLogsCommand, podsStatus, podUnread, containersOfPods } from './logs-util.js';
import { createLogPatterns } from './logpatterns-view.js';
import { inputPieces, PASTE_LIMIT, terminalSize } from './terminal-core.js';
import { serverChangedText, serverChangedTitle } from './forwards.js';
import { dockHeight } from './small.js';
import { sessionItems } from './menus-core.js';

const sessions = [];
let active = null;
let counter = 0;
let highlightOwner = null;
let podOwner = null;
const POD_COLORS = 8;
const XTERM_DARK = { background: '#181a1c', foreground: '#d4d6d8', cursor: '#f1f3f5', cursorAccent: '#181a1c', selectionBackground: '#3d90ce66', black: '#282a2d', red: '#ce3933', green: '#4caf50', yellow: '#ff9800', blue: '#3d90ce', magenta: '#c93dce', cyan: '#26a69a', white: '#aaacae', brightBlack: '#787b7c', brightRed: '#e85555', brightGreen: '#66bb6a', brightYellow: '#ffb74d', brightBlue: '#64a9e0', brightMagenta: '#d670da', brightCyan: '#4db6ac', brightWhite: '#f1f3f5' };
const XTERM_LIGHT = { background: '#ffffff', foreground: '#2b2f36', cursor: '#15181d', cursorAccent: '#ffffff', selectionBackground: '#2f6f9a33', black: '#2b2f36', red: '#b4403a', green: '#2f8f4e', yellow: '#a9711a', blue: '#2f6f9a', magenta: '#8a4d8a', cyan: '#2a7c70', white: '#6b7380', brightBlack: '#5d6570', brightRed: '#c9514b', brightGreen: '#3aa15e', brightYellow: '#b98228', brightBlue: '#3b82b0', brightMagenta: '#9d5e9d', brightCyan: '#3a8f82', brightWhite: '#15181d' };
const xtermTheme = () => currentTheme() === 'light' ? XTERM_LIGHT : XTERM_DARK;
const terminals = new Set();
onThemeChange(() => { for (const terminal of terminals) { try { terminal.options.theme = xtermTheme(); } catch { /* Disposed. */ } } });

const dock = () => $('#dock');
// What the dock and the page above it share: the workspace without its bars.
function sharedHeight() {
  const workspace = dock().parentElement;
  if (!workspace?.clientHeight) return window.innerHeight;
  return [...workspace.children].reduce((left, node) => (node === dock() || node.matches('main, #console-host') ? left : left - node.offsetHeight), workspace.clientHeight);
}
// Only the height the user asked for is remembered, never what a low window made of it.
const rememberedHeight = () => readStore('rubban.dock.height', 300);
function setHeight(wanted) {
  if (!dock().classList.contains('maximized')) dock().style.height = `${dockHeight({ wanted, page: sharedHeight(), windowHeight: window.innerHeight })}px`;
}
function show() { dock().classList.remove('hidden'); setHeight(rememberedHeight()); }
function renderTabs() {
  const tabs = sessions.map(session => {
    const tab = el('div', { class: `dock-tab${session === active ? ' active' : ''}`, role: 'tab', 'aria-selected': String(session === active), title: session.title, tabindex: '0', 'data-session': session.id },
      el('span', { class: `dock-tab-icon ${session.kind}`, text: session.kind === 'logs' ? '≋' : '›_' }),
      el('span', { class: 'dock-tab-title', text: session.title }),
      session.movedNote ? el('span', { class: 'dock-tab-moved', title: serverChangedTitle, 'aria-label': serverChangedTitle, text: '!' }) : null,
      el('span', { class: `dock-tab-state ${session.status || ''}` }),
      el('button', { type: 'button', class: 'dock-tab-close', 'aria-label': `Close ${session.title}`, text: '×', onclick: event => { event.stopPropagation(); close(session); } }));
    tab._menu = () => sessionItems({ title: session.title, command: session.command, count: sessions.length }, { copy: hooks.copy, close: () => close(session), closeAll, closeOthers: () => { activate(session); for (const other of [...sessions]) if (other !== session) close(other); } });
    tab.addEventListener('click', () => activate(session));
    tab.addEventListener('keydown', event => { if ((event.key === 'Enter' || event.key === ' ') && event.target === tab) { event.preventDefault(); activate(session); } });
    tab.addEventListener('auxclick', event => { if (event.button === 1) close(session); });
    return tab;
  });
  keepFocus($('#dock-tabs'), () => $('#dock-tabs').replaceChildren(...tabs));
}
// The server says the session's context name now points at another cluster: the session stays
// connected to the old one, so its tab gets a mark and the session one line saying so. When the
// name points back at that cluster, the server says so and both go.
function markMoved(session, next) {
  if (session.movedNote) return;
  session.movedNote = el('div', { class: 'callout warn dock-moved', role: 'status', text: serverChangedText(session.context, next) });
  session.root.prepend(session.movedNote);
  renderTabs(); hooks.contextsMoved?.();
}
function clearMoved(session) {
  if (!session.movedNote) return;
  session.movedNote.remove(); session.movedNote = null;
  renderTabs(); hooks.contextsMoved?.();
}
function setStatus(session, text, level = '') {
  session.statusText = text; session.status = level;
  if (session === active) $('#dock-status').textContent = text;
  renderTabs();
}
export function activate(session) {
  active = session;
  for (const s of sessions) s.root.classList.toggle('hidden', s !== session);
  $('#dock-status').textContent = session.statusText || '';
  renderTabs(); show();
  session.onShow?.();
}
function add(session) {
  session.id = ++counter;
  sessions.push(session);
  $('#dock-body').append(session.root);
  activate(session);
  return session;
}
export function close(session) {
  const index = sessions.indexOf(session);
  if (index < 0) return;
  sessions.splice(index, 1);
  try { session.dispose(); } catch { /* Already closed. */ }
  session.root.remove();
  if (active === session) active = sessions[Math.min(index, sessions.length - 1)] || null;
  if (active) activate(active); else { dock().classList.add('hidden'); renderTabs(); }
}
export function closeAll() { for (const session of [...sessions]) close(session); }
export function closeForContext(context) { for (const session of [...sessions]) if (session.context && session.context !== context) close(session); }

// ---- Logs ---------------------------------------------------------------------------------------
const SINCE = [['', 'All time'], ['300', '5 minutes'], ['900', '15 minutes'], ['3600', '1 hour'], ['21600', '6 hours'], ['86400', '24 hours']];
const TAIL = [['100', '100 lines'], ['500', '500 lines'], ['1000', '1,000 lines'], ['5000', '5,000 lines'], ['-1', 'All lines']];
export function openLogs(target) {
  const prefs = readStore('rubban.logs.options', {});
  const options = { container: target.container || '', previous: Boolean(target.previous), timestamps: Boolean(prefs.timestamps), wrap: prefs.wrap !== false, json: prefs.json !== false, follow: true, since: target.since || '', tail: prefs.tail || '500' };
  // The container asked for is always in the picker, even when the pod spec at hand does not list it
  // (an init container known only from its status), so the picker never shows a blank choice.
  let containers = [...new Set([...(target.containers || []), ...(target.container && target.container !== '*' ? [target.container] : [])])];
  if (!options.container && target.pod && containers.length === 1) options.container = containers[0];
  if (!options.container && target.pod && containers.length > 1) options.container = target.defaultContainer || containers[0];
  const output = el('div', { class: `log-output${options.wrap ? ' wrap' : ''}`, tabindex: '0' });
  // The text lives in text nodes that are only ever appended to (a small last node grows, then a new one
  // starts: appending to one big node costs time in proportion to its length), each in a <pre> that ends
  // with a line, so a new line lays out the last <pre> and not the whole log (cutLines). A <pre> and not a
  // <div>: copied lines keep their line breaks where they are pasted as formatted text. `starts` holds
  // each node's offset in the whole text, so search and highlights address the text by offset (rangeOf).
  // `lines` is the raw buffer it is drawn from, so filters and Pause can redraw without asking the cluster
  // again.
  let textNodes = []; let starts = []; let textLength = 0; let midLine = false;
  const appendText = text => {
    for (const piece of cutLines(text)) {
      const last = textNodes[textNodes.length - 1];
      if (last && last.length < CHUNK_APPEND_LIMIT) last.appendData(piece);
      else {
        const node = document.createTextNode(piece);
        // The rest of a line that came without its newline stays in that line's <pre>.
        if (midLine) last.parentNode.append(node); else output.append(el('pre', {}, node));
        textNodes.push(node); starts.push(textLength);
      }
      textLength += piece.length; midLine = !piece.endsWith('\n');
    }
  };
  const setText = text => { output.replaceChildren(); textNodes = []; starts = []; textLength = 0; midLine = false; appendText(text); };
  const allText = () => textNodes.map(node => node.data).join('');
  const rangeOf = (start, end) => {
    const range = new Range();
    const from = chunkAt(starts, start); const to = chunkAt(starts, Math.max(start, end - 1));
    range.setStart(textNodes[from], start - starts[from]); range.setEnd(textNodes[to], end - starts[to]);
    return range;
  };
  const containerSelect = el('select', { class: 'dock-select', 'aria-label': 'Container' });
  const fillContainers = () => {
    const keep = containerSelect.value;
    // replaceChildren takes nodes only (an array or null would become a text node), so spread and filter.
    containerSelect.replaceChildren(...[
      target.pod ? null : el('option', { value: '', text: 'All containers' }),
      containers.length > 1 && target.pod ? el('option', { value: '*', text: 'All containers' }) : null,
      ...containers.map(name => el('option', { value: name, text: name }))].filter(Boolean));
    containerSelect.value = [...containerSelect.options].some(option => option.value === keep) ? keep : '';
  };
  fillContainers();
  containerSelect.value = options.container || (target.pod ? containers[0] || '' : '');
  // A free Since value (Custom…) shows as its own selected option until the tab closes.
  const appliedOption = el('option', { value: 'applied', hidden: true });
  const sinceSelect = el('select', { class: 'dock-select', 'aria-label': 'Since' }, SINCE.map(([value, label]) => el('option', { value, text: label })), appliedOption, el('option', { value: 'custom', text: 'Custom…' }));
  sinceSelect.value = options.since;
  let customSince = null; let sinceBefore = sinceSelect.value;
  const tailSelect = el('select', { class: 'dock-select', 'aria-label': 'Lines' }, TAIL.map(([value, label]) => el('option', { value, text: label })));
  tailSelect.value = options.tail;
  const toggle = (label, key, title) => { const node = el('label', { class: 'dock-toggle', title }, el('input', { type: 'checkbox', checked: options[key] }), label); node.querySelector('input').addEventListener('change', event => { options[key] = event.target.checked; if (key === 'wrap') { output.classList.toggle('wrap', options.wrap); savePrefs(); } else if (key === 'follow') { if (options.follow) output.scrollTop = output.scrollHeight; } else { savePrefs(); connect(); } }); return node; };
  const savePrefs = () => writeStore('rubban.logs.options', { timestamps: options.timestamps, wrap: options.wrap, json: options.json, tail: options.tail });
  const searchInput = el('input', { type: 'search', class: 'dock-search', placeholder: 'Search logs', 'aria-label': 'Search logs' });
  const searchCount = el('span', { class: 'dock-search-count' });
  let matches = []; let matchIndex = -1;
  const highlightSupported = typeof CSS !== 'undefined' && CSS.highlights && typeof Highlight !== 'undefined';
  // The marks of the search (or of Go to time) are registered under names the whole page shares, so they
  // are those of the tab in front: a hidden tab keeps its count only, and marks its matches when it is shown.
  let marks = {}; let matchLength = 0;
  function showMarks() {
    if (!highlightSupported || session !== active) return;
    highlightOwner = session;
    for (const name of ['rubban-log-match', 'rubban-log-current']) if (marks[name]) CSS.highlights.set(name, marks[name]); else CSS.highlights.delete(name);
  }
  function markMatches() {
    const ranges = matches.map(start => rangeOf(start, start + matchLength));
    // Above the pod and ANSI colours, which use the default priority 0.
    marks = { 'rubban-log-match': Object.assign(new Highlight(...ranges), { priority: 1 }), 'rubban-log-current': Object.assign(new Highlight(ranges[matchIndex]), { priority: 2 }) };
    showMarks();
    return ranges[matchIndex];
  }
  function search(step = 0) {
    const needle = searchInput.value;
    marks = {};
    if (!needle) { matches = []; matchIndex = -1; searchCount.textContent = ''; showMarks(); return; }
    const text = allText();
    const lower = text.toLowerCase(); const query = needle.toLowerCase();
    const found = []; let at = lower.indexOf(query);
    while (at >= 0 && found.length < 5000) { found.push(at); at = lower.indexOf(query, at + query.length); }
    matches = found; matchLength = query.length;
    if (!found.length) { searchCount.textContent = 'No matches'; matchIndex = -1; showMarks(); return; }
    matchIndex = step === 0 && matchIndex < 0 ? found.length - 1 : (matchIndex + step + found.length) % found.length;
    if (highlightSupported && session === active) {
      const rect = markMatches().getBoundingClientRect(); const box = output.getBoundingClientRect();
      if (rect.top < box.top || rect.bottom > box.bottom) { options.follow = false; followToggle.querySelector('input').checked = false; output.scrollTop += rect.top - box.top - box.height / 2; }
    }
    searchCount.textContent = `${matchIndex + 1} / ${found.length}${found.length >= 5000 ? '+' : ''}`;
  }
  searchInput.addEventListener('input', () => { matchIndex = -1; search(0); });
  searchInput.addEventListener('keydown', event => { if (event.key === 'Enter') { event.preventDefault(); search(event.shiftKey ? -1 : 1); } });

  // ---- the raw buffer, filters, pause and pod colours
  const lines = []; const lineStyles = []; let rendered = 0; let rest = ''; let restTimer = null; let bytes = 0; let needsFull = false;
  const colors = createPodColors(POD_COLORS);
  const hiddenPods = new Set(); const knownPods = new Set();
  let include = null; let exclude = null; let paused = false; let pods = [];
  const slotHighlights = highlightSupported ? Array.from({ length: POD_COLORS }, () => new Highlight()) : [];
  // Colours the container wrote (ANSI codes), one highlight per style, registered with the pod colours.
  const ansiHighlights = highlightSupported ? new Map(ANSI_STYLES.map(style => [style, new Highlight()])) : new Map();
  const registerPodHighlights = () => {
    if (!highlightSupported) return;
    podOwner = session; slotHighlights.forEach((highlight, slot) => CSS.highlights.set(`rubban-pod-${slot}`, highlight));
    ansiHighlights.forEach((highlight, style) => CSS.highlights.set(`rubban-ansi-${style}`, highlight));
  };
  const addMarks = (marks, base, colours = []) => {
    if (!highlightSupported) return;
    for (const span of colours) {
      const range = rangeOf(base + span.start, base + span.end);
      ansiHighlights.get(span.style).add(range);
    }
    for (const mark of marks) {
      const range = rangeOf(base + mark.start, base + mark.end);
      slotHighlights[colors.indexOf(mark.pod)].add(range);
    }
  };
  const patterns = createLogPatterns({ colors, output, refilter: () => renderAll(), paused: () => paused });
  const filterOptions = () => patterns.filters({ include, exclude, hidden: hiddenPods });
  const legend = el('span', { class: 'log-legend' });
  // A pod nothing is followed of has a dashed chip; what is missing of a pod is in the chip's title.
  const drawLegend = () => legend.replaceChildren(...[...knownPods].map(pod => {
    const listed = pods.find(item => item.pod === pod);
    const chip = el('button', { type: 'button', class: `log-chip${hiddenPods.has(pod) ? ' off' : ''}${podUnread(listed, options.container) ? ' unread' : ''}`, style: `color:var(--log-pod-${colors.indexOf(pod)})`, title: `${hiddenPods.has(pod) ? 'Show' : 'Hide'} ${pod}${listed?.unread?.length ? `\nNot followed: ${listed.unread.join(', ')}` : ''}`, 'aria-pressed': String(!hiddenPods.has(pod)) }, pod);
    chip.addEventListener('click', () => { if (hiddenPods.has(pod)) hiddenPods.delete(pod); else hiddenPods.add(pod); drawLegend(); renderAll(); });
    return chip;
  }));
  const notePod = pod => { if (!knownPods.has(pod)) { colors.indexOf(pod); knownPods.add(pod); drawLegend(); } };
  const pauseButton = button('Pause', () => { paused = !paused; if (!paused) { if (needsFull) renderAll(); else renderTail(); } pauseLabel(); }, 'quiet compact');
  const pauseLabel = () => { pauseButton.textContent = paused ? `Resume${lines.length > rendered ? ` (${lines.length - rendered} new)` : ''}` : 'Pause'; pauseButton.classList.toggle('active', paused); };
  // Readable JSON lines: shown as time, level, message and fields; the buffer keeps the raw lines.
  const lineView = () => { if (!options.json) return null; const today = new Date().toISOString().slice(0, 10); return line => readableJson(line, today); };
  const clearHighlights = () => { for (const highlight of [...slotHighlights, ...ansiHighlights.values()]) highlight.clear(); };
  function renderAll() {
    needsFull = false;
    const { text, marks, colours } = renderLines(lines, filterOptions(), lineStyles, lineView());
    clearHighlights();
    setText(text); rendered = lines.length;
    addMarks(marks, 0, colours);
    if (options.follow) output.scrollTop = output.scrollHeight;
    if (searchInput.value) { matchIndex = -1; search(0); }
    pauseLabel();
  }
  function renderTail() {
    if (paused) { pauseLabel(); return; }
    const fresh = lines.slice(rendered); const freshStyles = lineStyles.slice(rendered); rendered = lines.length;
    const { text, marks, colours } = renderLines(fresh, filterOptions(), freshStyles, lineView());
    if (!text) return;
    const base = textLength;
    appendText(text); addMarks(marks, base, colours);
    if (options.follow) output.scrollTop = output.scrollHeight;
  }
  function ingest(chunk) {
    const split = splitLines(rest, chunk); rest = split.rest;
    split.lines.forEach((line, i) => { lines.push(line); lineStyles.push(split.styles[i]); bytes += line.length; const info = podOf(line); if (info) notePod(info.pod); });
    patterns.ingest(split.lines);
    clearTimeout(restTimer); restTimer = rest ? setTimeout(() => { if (rest) { const { text: line, spans } = parseAnsi(rest); lines.push(line); lineStyles.push(spans.length ? spans : null); patterns.ingest([line]); bytes += line.length; rest = ''; renderTail(); } }, 300) : null;
    if (bytes > 4000000) {
      // Drop the oldest lines down to 3 MB and draw again.
      let drop = 0; while (bytes > 3000000 && drop < lines.length) bytes -= lines[drop++].length;
      lines.splice(0, drop); lineStyles.splice(0, drop); rendered = Math.max(0, rendered - drop);
      if (paused) needsFull = true; else renderAll();
      return;
    }
    renderTail();
  }
  const parseFilterBox = input => { const parsed = parseFilter(input.value); input.classList.toggle('invalid', Boolean(parsed?.error)); input.title = parsed?.error || 'Plain text, or /regex/'; return parsed; };
  const includeInput = el('input', { type: 'search', class: 'dock-search narrow', placeholder: 'Include', 'aria-label': 'Include lines matching', title: 'Plain text, or /regex/' });
  const excludeInput = el('input', { type: 'search', class: 'dock-search narrow', placeholder: 'Exclude', 'aria-label': 'Exclude lines matching', title: 'Plain text, or /regex/' });
  let filterTimer = null;
  const refilter = () => { clearTimeout(filterTimer); filterTimer = setTimeout(() => { include = parseFilterBox(includeInput); exclude = parseFilterBox(excludeInput); renderAll(); }, 150); };
  includeInput.addEventListener('input', refilter); excludeInput.addEventListener('input', refilter);

  const followToggle = toggle('Follow', 'follow', 'Keep scrolling to the newest lines');
  // `text` may be a function, so a command that cannot be built safely fails as a toast with the reason.
  const copy = task(async (text, message) => { await navigator.clipboard.writeText(typeof text === 'function' ? text() : text); toast(message); });
  const number = count => count.toLocaleString('en-US');
  const countText = count => `${number(count)} ${count === 1 ? 'line' : 'lines'}`;
  const setWrap = on => { options.wrap = on; output.classList.toggle('wrap', on); savePrefs(); };
  const kubectlCommand = () => kubectlLogsCommand({ context: target.context, namespace: target.namespace, pod: target.pod, selector: target.selector, container: target.pod ? options.container : options.container || '*',
    since: options.since, sinceTime: options.sinceTime, tail: options.tail, previous: options.previous, timestamps: options.timestamps, follow: options.follow, pods: pods.length, containers: containers.length });
  const clearBuffer = () => { lines.length = 0; lineStyles.length = 0; rendered = 0; rest = ''; bytes = 0; patterns.reset(); renderAll(); search(0); };
  // A one-field popup under a control: Enter or the button applies (onApply returns an error to keep it
  // open), Escape or a click elsewhere closes it; focus goes back to the control either way.
  function ask(anchor, { label, placeholder, help, action, onApply, onCancel }) {
    const input = el('input', { type: 'text', class: 'dock-search', placeholder, 'aria-label': label, autocomplete: 'off', spellcheck: 'false' });
    const note = el('div', { class: 'dock-ask-help', text: help });
    const form = el('form', { class: 'dock-ask', 'aria-label': label }, el('div', { class: 'dock-ask-row' }, el('span', { text: label }), input, el('button', { type: 'submit', class: 'compact primary' }, action)), note);
    let done = false;
    form.addEventListener('submit', event => {
      event.preventDefault();
      const error = onApply(input.value);
      input.classList.toggle('invalid', Boolean(error));
      if (error) { note.textContent = error; return; }
      done = true; closeMenus(); anchor.focus();
    });
    popup(anchor, form); input.focus();
    new MutationObserver((_, observer) => { if (!form.isConnected) { observer.disconnect(); if (!done) { onCancel?.(); anchor.focus(); } } }).observe(document.body, { childList: true });
  }
  function askSince() {
    ask(sinceSelect, { label: 'Since', placeholder: '2h30m', action: 'Show', help: 'A duration (2h30m, 45m), a time today (03:12) or a date and time (2026-12-14T03:12:00Z).',
      onApply: value => {
        const parsed = parseSince(value);
        if (parsed.error) return parsed.error;
        customSince = parsed; appliedOption.textContent = parsed.label; appliedOption.hidden = false;
        sinceSelect.value = sinceBefore = 'applied'; connect();
        return null;
      },
      onCancel: () => { sinceSelect.value = sinceBefore; } });
  }
  function goToTime() {
    ask(moreButton, { label: 'Go to time', placeholder: '03:12', action: 'Go', help: 'A time today (03:12 or 03:12:30) or a date and time (2026-12-14T03:12:00Z).',
      onApply: value => {
        const parsed = parseInstant(value);
        if (parsed.error) return parsed.error;
        const found = findLineAt(allText(), parsed.at);
        if (found.start === undefined) return found.newest ? `No line at or after ${value.trim()}; the newest is ${new Date(found.newest).toLocaleTimeString('en-GB')}.` : 'No line here has a timestamp yet.';
        options.follow = false; followToggle.querySelector('input').checked = false;
        const range = rangeOf(found.start, found.end);
        if (highlightSupported) { marks = { 'rubban-log-current': Object.assign(new Highlight(range), { priority: 2 }) }; showMarks(); }
        const rect = range.getBoundingClientRect(); const box = output.getBoundingClientRect();
        output.scrollTop += rect.top - box.top - box.height / 3;
        return null;
      } });
  }
  const moreButton = el('button', { type: 'button', class: 'quiet compact dock-more', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More log options' }, 'More ▾');
  moreButton.addEventListener('click', event => {
    event.stopPropagation();
    // Copies and Download keep the text without escape codes. "Copy shown lines" copies what is on
    // screen (readable JSON when that view is on); "Copy all lines" and Download keep the raw lines.
    const shownLines = lines.filter(line => passes(line, filterOptions()));
    const shown = shownLines.join(''); const all = lines.join('');
    const onScreen = options.json ? shownText(lines, filterOptions(), lineView()) : shown;
    const menu = popupMenu(moreButton, [
      { checkbox: true, label: 'Wrap long lines', checked: options.wrap, onChange: setWrap },
      { checkbox: true, label: 'Readable JSON lines', checked: options.json, onChange: on => { options.json = on; savePrefs(); renderAll(); } },
      { label: 'Go to time…', disabled: !options.timestamps, title: options.timestamps ? '' : 'Turn on Timestamps first', action: goToTime },
      '-',
      { label: `Copy shown lines (${number(shownLines.length)})`, disabled: !shown, title: options.json ? 'As shown: JSON lines in their readable form' : 'The lines the filters let through', action: () => copy(onScreen, `${countText(shownLines.length)} copied.`) },
      { label: `Copy all lines (${number(lines.length)}, raw)`, disabled: !lines.length, title: 'Every line as received, JSON lines unchanged', action: () => copy(all, `${countText(lines.length)} copied.`) },
      { label: 'Copy as kubectl command', action: () => copy(kubectlCommand, 'kubectl command copied.') },
      '-',
      { label: 'Download shown lines (raw)', disabled: !shown, title: 'The shown lines as received, JSON lines unchanged', action: () => download(`${(target.pod || target.title || 'logs').replace(/[^\w.-]+/g, '_')}${options.container && options.container !== '*' ? `-${options.container}` : ''}.log`, shown) },
      { label: 'Clear', action: clearBuffer },
    ]);
    moreButton.setAttribute('aria-expanded', 'true');
    new MutationObserver((_, observer) => { if (!menu.isConnected) { moreButton.setAttribute('aria-expanded', 'false'); observer.disconnect(); } }).observe(document.body, { childList: true });
  });
  // Row 1 is what is fetched (the source and kubectl's arguments), row 2 how it is read (follow,
  // filter, find), row 3 the pod legend, pattern chips and spike banner, shown only when it has any.
  const toolbar = el('div', { class: 'dock-toolbar' },
    el('div', { class: 'dock-row' },
      el('span', { class: 'dock-target', text: target.pod || `selector ${target.selector}`, title: target.pod || `selector ${target.selector}` }), patterns.toggle,
      containers.length || !target.pod ? containerSelect : null, sinceSelect, tailSelect,
      target.pod ? toggle('Previous', 'previous', 'Logs of the previous terminated container') : null,
      toggle('Timestamps', 'timestamps', 'Prefix each line with its timestamp'),
      el('span', { class: 'spacer' }), moreButton),
    el('div', { class: 'dock-row' },
      followToggle, pauseButton, includeInput, excludeInput,
      el('span', { class: 'spacer' }),
      searchInput, searchCount,
      Object.assign(button('▴', () => search(-1), 'quiet compact icon-text'), { title: 'Previous match (Shift+Enter)', ariaLabel: 'Previous match' }), Object.assign(button('▾', () => search(1), 'quiet compact icon-text'), { title: 'Next match (Enter)', ariaLabel: 'Next match' })),
    el('div', { class: 'dock-row extras' }, legend, patterns.bar));
  const root = el('div', { class: 'dock-session logs' }, toolbar, output, patterns.root);
  let socket = null; let researchTimer = null;
  // Follow ends when the user scrolls up. The wheel says so at once, before the next line puts the log back
  // at its end; any other scroll away from the end counts once the log has been pressed (its scroll bar
  // takes no focus) or has the focus. A redraw or another width moves the text too, and must not count.
  const stopFollowing = () => { options.follow = false; followToggle.querySelector('input').checked = false; };
  let pressed = false;
  output.addEventListener('wheel', event => { if (options.follow && event.deltaY < 0 && !event.ctrlKey && !event.shiftKey && output.scrollTop > 0) stopFollowing(); }, { passive: true });
  root.addEventListener('pointerdown', event => { pressed = output.contains(event.target); });
  output.addEventListener('scroll', () => { const atBottom = output.scrollHeight - output.scrollTop - output.clientHeight < 40; if (!atBottom && options.follow && (pressed || document.activeElement === output)) stopFollowing(); });
  // Control messages arrive as binary frames: the pods of the selector and the state of each reader.
  function control(message) {
    if (message.type === 'pods') {
      pods = message.items || [];
      for (const item of pods) notePod(item.pod);
      drawLegend();
      containers = [...new Set([...containers, ...containersOfPods(pods)])]; fillContainers();
      setStatus(session, podsStatus(pods), 'good');
    } else if (message.type === 'reader' && message.state === 'started') setStatus(session, podsStatus(pods), 'good');
    else if (message.type === 'moved') { if (message.moved === false) clearMoved(session); else markMoved(session, 'Reopen these logs to read from the new one.'); }
  }
  function connect() {
    clearMoved(session);
    socket?.close(); lines.length = 0; lineStyles.length = 0; rendered = 0; rest = ''; bytes = 0; pods = []; patterns.reset(); renderAll();
    options.container = containerSelect.value; options.tail = tailSelect.value;
    const custom = sinceSelect.value === 'applied' ? customSince : null;
    options.since = custom ? custom.since || '' : sinceSelect.value; options.sinceTime = custom?.sinceTime || '';
    const query = { context: target.context, namespace: target.namespace, tail: options.tail, timestamps: options.timestamps ? 'true' : undefined, since: options.since || undefined, sinceTime: options.sinceTime || undefined, follow: 'true' };
    if (target.pod) Object.assign(query, { pod: target.pod, container: options.container || undefined, previous: options.previous ? 'true' : undefined });
    else Object.assign(query, { selector: target.selector, container: options.container || '*' });
    if (options.previous) query.follow = 'false';
    setStatus(session, 'Connecting…', 'pending');
    const ws = new WebSocket(socketURL('/api/logs', query)); socket = ws; ws.binaryType = 'arraybuffer';
    ws.addEventListener('open', () => { if (socket === ws) setStatus(session, options.previous ? 'Previous container logs' : target.pod ? 'Streaming' : podsStatus(pods), 'good'); });
    ws.addEventListener('message', event => {
      if (socket !== ws) return;
      if (typeof event.data !== 'string') { try { control(JSON.parse(new TextDecoder().decode(event.data))); } catch { /* Not a control message. */ } return; }
      ingest(event.data);
      if (searchInput.value && !researchTimer) researchTimer = setTimeout(() => { researchTimer = null; const keep = matchIndex; search(0); if (keep >= 0 && keep < matches.length) matchIndex = keep; }, 400);
    });
    ws.addEventListener('close', event => { if (socket === ws) setStatus(session, `Stream ended${event.reason && event.code !== 1000 ? ` · ${event.reason}` : ''}`, 'done'); });
    ws.addEventListener('error', () => { if (socket === ws) setStatus(session, 'Log connection failed', 'bad'); });
  }
  containerSelect.addEventListener('change', connect); sinceSelect.addEventListener('change', () => { if (sinceSelect.value === 'custom') askSince(); else { sinceBefore = sinceSelect.value; connect(); } }); tailSelect.addEventListener('change', () => { options.tail = tailSelect.value; savePrefs(); connect(); });
  const session = { kind: 'logs', context: target.context, title: target.title || `${target.pod}${options.container && options.container !== '*' ? ` · ${options.container}` : ''}`, root,
    dispose: () => { socket?.close(); socket = null; clearTimeout(researchTimer); clearTimeout(restTimer); clearTimeout(filterTimer); patterns.dispose(); if (highlightSupported) { if (highlightOwner === session) { CSS.highlights.delete('rubban-log-match'); CSS.highlights.delete('rubban-log-current'); } if (podOwner === session) { slotHighlights.forEach((_, slot) => CSS.highlights.delete(`rubban-pod-${slot}`)); ansiHighlights.forEach((_, style) => CSS.highlights.delete(`rubban-ansi-${style}`)); podOwner = null; } } },
    command: kubectlCommand, copy: () => window.getSelection()?.toString() || allText(), onShow: () => { registerPodHighlights(); if (highlightSupported && matches.length && matchIndex >= 0 && !marks['rubban-log-current']) markMatches(); else showMarks(); if (options.follow) output.scrollTop = output.scrollHeight; } };
  add(session);
  registerPodHighlights();
  options.tail = tailSelect.value;
  connect();
  return session;
}

// ---- Terminals ----------------------------------------------------------------------------------
export async function openTerminal(target = {}) {
  const host = el('div', { class: 'terminal-host' });
  const root = el('div', { class: 'dock-session terminal' }, host);
  let socket = null; let terminal = null; let fit = null;
  const session = {
    kind: 'terminal', context: target.context, title: target.title || 'Local shell', root,
    dispose: () => { socket?.close(); socket = null; if (terminal) terminals.delete(terminal); terminal?.dispose(); terminal = null; },
    copy: () => terminal?.getSelection() || '',
    onShow: () => { requestAnimationFrame(() => { try { fit?.fit(); terminal?.focus(); } catch { /* Not visible yet. */ } }); },
    fit: () => { try { fit?.fit(); } catch { /* Hidden. */ } },
  };
  add(session);
  setStatus(session, 'Connecting…', 'pending');
  try {
    const { Terminal, FitAddon } = await import('/vendor.js');
    if (!sessions.includes(session)) return session;
    terminal = new Terminal({ cursorBlink: false, fontSize: 12, scrollback: 10000, fontFamily: "'JetBrains Mono', 'Cascadia Code', Consolas, monospace", theme: xtermTheme() }); terminals.add(terminal);
    fit = new FitAddon(); terminal.loadAddon(fit); terminal.open(host);
    const fits = fit.proposeDimensions.bind(fit); fit.proposeDimensions = () => terminalSize(fits()); // what fit() resizes to
    fit.fit();
    const query = target.run ? { context: target.context, run: target.run } : target.node ? { context: target.context, node: target.node, image: target.image } : target.pod ? { context: target.context, namespace: target.namespace, pod: target.pod, container: target.container, attach: target.attach ? 'true' : undefined } : target.context ? { context: target.context, namespace: target.namespace } : {};
    const ws = new WebSocket(socketURL('/api/terminal', { ...query, cols: terminal.cols, rows: terminal.rows })); socket = ws;
    ws.addEventListener('open', () => { if (socket !== ws) return; setStatus(session, target.node ? 'Starting node shell pod…' : 'Connected', 'good'); ws.send(JSON.stringify({ type: 'resize', cols: terminal.cols, rows: terminal.rows })); terminal.focus(); });
    ws.addEventListener('message', event => {
      if (socket !== ws) return;
      let data; try { data = JSON.parse(event.data); } catch { terminal.write(event.data); return; }
      if (data.type === 'data') { terminal.write(data.data); if (session.status === 'good' && target.node && session.statusText !== 'Connected') setStatus(session, 'Connected', 'good'); }
      else if (data.type === 'error' || data.type === 'status') { const text = data.message || data.error || data.data || data.status || 'Terminal status changed'; setStatus(session, text, data.type === 'error' ? 'bad' : 'good'); terminal.writeln(`\r\n${text}`); }
      else if (data.type === 'moved') { if (data.moved === false) clearMoved(session); else markMoved(session, 'Open a new terminal to reach the new one.'); }
      else if (data.type === 'exit') { session.exited = true; setStatus(session, `Exited${data.code !== undefined ? ` (${data.code})` : ''}`, 'done'); target.onExit?.(data.code); }
    });
    // xterm hands over a paste as one string.
    terminal.onData(data => {
      if (ws.readyState !== WebSocket.OPEN) return;
      if (data.length > PASTE_LIMIT) { toast(`Not pasted: a terminal takes ${PASTE_LIMIT.toLocaleString('en-US')} characters at once, and this is ${data.length.toLocaleString('en-US')}.`, true); return; }
      for (const piece of inputPieces(data)) ws.send(JSON.stringify({ type: 'input', data: piece }));
    });
    terminal.onResize(size => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', ...size })); });
    // The server closes right after it reports the exit: keep "Exited (7)" rather than "Session closed".
    ws.addEventListener('close', () => { if (socket === ws && !session.exited) setStatus(session, 'Session closed', 'done'); });
    ws.addEventListener('error', () => { if (socket === ws) setStatus(session, 'Terminal connection failed', 'bad'); });
  } catch (error) {
    setStatus(session, 'Terminal unavailable', 'bad');
    host.replaceChildren(el('div', { class: 'callout error', text: `Terminal could not start: ${error.message}` }));
  }
  return session;
}

// ---- Dock chrome --------------------------------------------------------------------------------
export function setupDock() {
  $('#dock-close').addEventListener('click', () => { if (active) close(active); });
  $('#dock-new').addEventListener('click', () => openTerminal(localShellTarget()));
  $('#dock-max').addEventListener('click', () => { const maximized = dock().classList.toggle('maximized'); if (!maximized) show(); else dock().style.height = ''; active?.onShow?.(); });
  $('#dock-min').addEventListener('click', () => { dock().classList.add('hidden'); });
  $('#dock-copy').addEventListener('click', task(async () => { const text = active?.copy?.(); if (!text) { toast('Select text to copy.'); return; } await navigator.clipboard.writeText(text); toast('Copied to clipboard.'); }));
  const handle = $('#dock-resize');
  handle.addEventListener('pointerdown', event => {
    event.preventDefault(); handle.setPointerCapture(event.pointerId);
    const startY = event.clientY; const startHeight = dock().getBoundingClientRect().height; let asked = 0;
    if (dock().classList.contains('maximized')) { dock().classList.remove('maximized'); setHeight(rememberedHeight()); }
    const move = moveEvent => { asked = Math.max(150, Math.round(startHeight + startY - moveEvent.clientY)); setHeight(asked); active?.fit?.(); };
    const up = () => { handle.removeEventListener('pointermove', move); if (asked) writeStore('rubban.dock.height', asked); active?.onShow?.(); };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', up, { once: true });
  });
  window.addEventListener('resize', () => { if (active && !dock().classList.contains('hidden')) setHeight(rememberedHeight()); active?.fit?.(); });
  window.addEventListener('beforeunload', closeAll);
}
export const hasSessions = () => sessions.length > 0;
// Local shells opened while a cluster is selected get a kubeconfig scoped to it.
export const localShellTarget = () => (state.context ? { title: `Shell · ${hooks.labelFor?.(state.context) || state.context}`, context: state.context, namespace: state.namespace === '*' ? '' : state.namespace } : { title: 'Local shell' });
export function toggleDock() { if (!sessions.length) { openTerminal(localShellTarget()); return; } if (dock().classList.contains('hidden')) activate(active || sessions[0]); else dock().classList.add('hidden'); }
export { state as dockState };
