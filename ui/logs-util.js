// Pure helpers of the log dock: the [pod/container] prefix the server puts on selector logs, include and
// exclude filters (plain text or /regex/), stable colours per pod and line splitting.

import { shellArg } from './shell.js';

const PREFIX = /^\[([^\]/\s]+)\/([^\]\s]+)\] /;

// { pod, container, prefix } for a prefixed line, null otherwise.
export function podOf(line) {
  const m = PREFIX.exec(line);
  return m ? { pod: m[1], container: m[2], prefix: m[0].length - 1 } : null;
}

// A matcher for a filter box: '' matches nothing special (null), /re/flags is a regular expression, anything
// else is a case-insensitive substring. An invalid expression gives { error }.
export function parseFilter(text) {
  const source = text.trim();
  if (!source) return null;
  const m = /^\/(.+)\/([a-z]*)$/.exec(source);
  if (m) {
    try { const re = new RegExp(m[1], m[2].replace(/[gy]/g, '')); return { test: line => re.test(line) }; } catch (error) { return { error: error.message }; }
  }
  const needle = source.toLowerCase();
  const substring = line => line.toLowerCase().includes(needle);
  // field=value also matches a JSON line whose field (a.b for nested ones) has that value.
  const field = /^([A-Za-z_@$][\w.@$-]*)=(.*)$/.exec(source);
  if (field) {
    const [, path, value] = field; const wanted = value.toLowerCase();
    return { test: line => { const fields = jsonOf(line)?.fields; return (fields !== undefined && fieldText(fieldAt(fields, path)) === wanted) || substring(line); } };
  }
  return { test: substring };
}

// Whether a line is shown. include/exclude are parseFilter results (null or with an error: ignored), hidden
// is the set of pods switched off in the legend.
export function passes(line, { include = null, exclude = null, hidden = null } = {}) {
  if (hidden?.size) { const info = podOf(line); if (info && hidden.has(info.pod)) return false; }
  if (include?.test && !include.test(line)) return false;
  if (exclude?.test && exclude.test(line)) return false;
  return true;
}

// One colour slot per pod, handed out in order of appearance and never changed: 0..size-1, then around.
export function createPodColors(size = 8) {
  const slots = new Map();
  return { indexOf(pod) { if (!slots.has(pod)) slots.set(pod, slots.size % size); return slots.get(pod); }, known: () => [...slots.keys()] };
}

// Terminal escape sequences that coloured loggers write (colours, cursor moves, window titles). The
// dock shows plain text: the codes are removed before search, filters and Download see the line, and
// the colours come back as highlights over that text (parseAnsi).
const ANSI = /\u001b(?:\[[0-?]*[ -/]*[@-~]|\][^\u0007\u001b]*(?:\u0007|\u001b\\)|[@-Z\\-_])/g;
// An unfinished sequence at the end of a line (before its newline, which stays).
const DANGLING = /\u001b(?:\[[0-?]*[ -/]*|\][^\u0007\u001b\n]*)?(?=\n?$)/;
export const stripAnsi = line => (line.includes('\u001b') ? line.replace(ANSI, '').replace(DANGLING, '') : line);

// The 8 basic colours (bright ones share them: on a light background a brighter colour is a weaker
// one), bold without a colour, and dim. Backgrounds, reverse, 256 and true colours are dropped.
export const ANSI_STYLES = ['0', '1', '2', '3', '4', '5', '6', '7', 'bold', 'dim'];
function applySGR(params, state) {
  const codes = params === '' ? [0] : params.split(';').map(part => (part === '' ? 0 : Number(part.split(':')[0])));
  for (let i = 0; i < codes.length; i++) {
    const code = codes[i];
    if (code === 0) { state.fg = null; state.bold = false; state.dim = false; }
    else if (code === 1) state.bold = true;
    else if (code === 2) state.dim = true;
    else if (code === 22) { state.bold = false; state.dim = false; }
    else if (code >= 30 && code <= 37) state.fg = code - 30;
    else if (code >= 90 && code <= 97) state.fg = code - 90;
    else if (code === 39) state.fg = null;
    else if (code === 38 || code === 48) {
      if (code === 38) state.fg = null;
      // 38;5;n and 38;2;r;g;b (and the same for backgrounds): skip their arguments.
      if (codes[i + 1] === 5) i += 2; else if (codes[i + 1] === 2) i += 4;
    }
  }
}
const styleOf = state => (state.fg !== null ? String(state.fg) : state.bold ? 'bold' : state.dim ? 'dim' : null);
// One line without its escape codes, and the coloured ranges of that text: { text, spans: [{ style,
// start, end }] }. Every line starts uncoloured, so a pod prefix in front of it never takes a colour.
export function parseAnsi(line) {
  if (!line.includes('\u001b')) return { text: line, spans: [] };
  const state = { fg: null, bold: false, dim: false };
  let text = ''; const spans = []; let last = 0;
  const add = chunk => {
    if (!chunk) return;
    const style = styleOf(state); const start = text.length; text += chunk;
    if (!style) return;
    const prev = spans[spans.length - 1];
    if (prev && prev.style === style && prev.end === start) prev.end = text.length; else spans.push({ style, start, end: text.length });
  };
  for (const match of line.replace(DANGLING, '').matchAll(ANSI)) {
    add(line.slice(last, match.index)); last = match.index + match[0].length;
    const sgr = /^\u001b\[([0-9;:]*)m$/.exec(match[0]);
    if (sgr) applySGR(sgr[1], state);
  }
  add(line.replace(DANGLING, '').slice(last));
  return { text, spans };
}

// Splits a chunk of output into complete lines (each keeps its newline, escape codes removed), the
// colours of each line (null when it has none) and the unfinished rest, which may still end inside a
// sequence.
export function splitLines(rest, chunk) {
  const text = rest + chunk;
  const cut = text.lastIndexOf('\n') + 1;
  const lines = []; const styles = [];
  if (cut) for (const raw of text.slice(0, cut).match(/[^\n]*\n/g)) { const { text: line, spans } = parseAnsi(raw); lines.push(line); styles.push(spans.length ? spans : null); }
  return { lines, styles, rest: text.slice(cut) };
}

// The text of the lines that pass, the offset of every pod prefix inside it ([{ pod, start, end }])
// and of every coloured range (`styles[i]` holds line i's spans from parseAnsi, or null).
// `view`, when given, may show a line differently ({ text, spans } or null for the line as it is):
// the readable form of JSON lines. Filters always test the line itself.
// The text "Copy shown lines" puts on the clipboard: exactly what the dock shows, so JSON lines are in
// their readable form while that view is on (selecting them with the mouse copies the same).
export function shownText(lines, options, view = null) { return renderLines(lines, options, [], view).text; }

export function renderLines(lines, options, styles = [], view = null) {
  let text = ''; const marks = []; const colours = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (!passes(line, options)) continue;
    const info = podOf(line);
    if (info) marks.push({ pod: info.pod, start: text.length, end: text.length + info.prefix });
    const shown = view?.(line);
    for (const span of (shown ? shown.spans : styles[i]) || []) colours.push({ style: span.style, start: text.length + span.start, end: text.length + span.end });
    text += shown ? shown.text : line;
  }
  return { text, marks, colours };
}
// The sentence for the status line from the pods the server reported. A pod's `unread` names its
// containers that are not followed: over the limit of readers, or because kubectl keeps failing.
export function podsStatus(pods) {
  if (!pods?.length) return 'Waiting for pods…';
  const running = pods.filter(pod => pod.phase === 'Running').length;
  const unread = pods.reduce((total, pod) => total + (pod.unread?.length || 0), 0);
  return `${pods.length} pod${pods.length === 1 ? '' : 's'}${running === pods.length ? '' : ` · ${running} running`}${unread ? ` · ${unread} container${unread === 1 ? '' : 's'} not followed` : ''}`;
}
// Whether nothing of a pod is followed, with the container picked in the dock ('' or '*': all of them).
export const podUnread = (pod, container = '') => Boolean(pod?.unread?.length) && (container && container !== '*' ? pod.unread.includes(container) : pod.unread.length >= (pod.containers || []).length);

// Containers across pods, in first-seen order.
export const containersOfPods = pods => [...new Set((pods || []).flatMap(pod => pod.containers || []))];

// The `kubectl logs` command for what the dock shows. Include and Exclude are the dock's own filters,
// not kubectl arguments, so they are left out. Throws when a value cannot be pasted safely (shell.js).
const sinceText = seconds => (seconds % 3600 === 0 ? `${seconds / 3600}h` : seconds % 60 === 0 ? `${seconds / 60}m` : `${seconds}s`);
export function kubectlLogsCommand({ context, namespace, pod, selector, container, since, sinceTime, tail, previous, timestamps, follow, pods = 0, containers = 0 }) {
  const args = ['kubectl'];
  if (context) args.push(shellArg(context, 'context name', { prefix: '--context=' }));
  if (namespace) args.push('-n', shellArg(namespace, 'namespace'));
  args.push('logs');
  if (pod) args.push(shellArg(pod, 'pod name'));
  else args.push('-l', shellArg(selector || '', 'selector'), '--prefix');
  if (!container || container === '*') { if (!pod || container === '*') args.push('--all-containers'); } else args.push('-c', shellArg(container, 'container name'));
  if (sinceTime) args.push(shellArg(sinceTime, 'time', { prefix: '--since-time=' }));
  else if (Number(since) > 0) args.push(`--since=${sinceText(Number(since))}`);
  // kubectl's default tail is every line for one pod but 10 for a selector.
  if (String(tail) !== '-1') args.push(`--tail=${Number(tail)}`); else if (!pod) args.push('--tail=-1');
  if (previous) args.push('--previous');
  if (timestamps) args.push('--timestamps');
  if (follow && !previous) {
    args.push('-f');
    const streams = pod ? (container === '*' ? containers : 1) : pods;
    if (streams > 5) args.push(`--max-log-requests=${streams}`);
  }
  return args.join(' ');
}

// ---- JSON lines
// A line that is a JSON object, after the pod prefix and kubectl's timestamp: { head, fields } where
// head is that prefix text. Lines repeat a lot (and filters ask again on every redraw), so results are
// kept in a bounded memo; anything else is rejected by its first character without parsing.
const KUBECTL_TIME = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d) /;
const jsonMemo = new Map();
const JSON_MEMO_CHARS = 16 * 1024 * 1024;
let jsonMemoChars = 0;
export const jsonMemoSize = () => ({ lines: jsonMemo.size, chars: jsonMemoChars });
export function jsonOf(line) {
  const pod = podOf(line);
  let at = pod ? pod.prefix + 1 : 0;
  const time = KUBECTL_TIME.exec(line.slice(at, at + 40));
  if (time) at += time[0].length;
  if (line[at] !== '{') return null;
  if (jsonMemo.has(line)) return jsonMemo.get(line);
  let result = null;
  try {
    const fields = JSON.parse(line.slice(at));
    if (fields && typeof fields === 'object' && !Array.isArray(fields)) result = { head: line.slice(0, at), fields };
  } catch { /* Not JSON after all. */ }
  // Bounded by count and by the text it holds: lines that left the buffer stay here until a clear, and
  // 50,000 lines of 200 KB would be gigabytes.
  if (jsonMemo.size >= 50000 || jsonMemoChars + line.length > JSON_MEMO_CHARS) { jsonMemo.clear(); jsonMemoChars = 0; }
  jsonMemo.set(line, result); jsonMemoChars += line.length;
  return result;
}
const fieldAt = (fields, path) => (Object.hasOwn(fields, path) ? fields[path] : path.split('.').reduce((value, key) => (value && typeof value === 'object' ? value[key] : undefined), fields));
// JSON.stringify recurses: a value nested thousands deep (JSON.parse takes it) throws, and a log line
// must never break the dock, so it then matches nothing and shows as written.
const stringified = value => { try { return JSON.stringify(value); } catch { return undefined; } };
const fieldText = value => (value === undefined ? undefined : typeof value === 'object' && value !== null ? stringified(value)?.toLowerCase() : String(value).toLowerCase());

const TIME_KEYS = ['ts', 'time', 'timestamp', '@timestamp'];
const LEVEL_KEYS = ['level', 'lvl', 'severity', 'levelname'];
const MESSAGE_KEYS = ['msg', 'message'];
// pino and bunyan write numeric levels.
const NUMERIC_LEVELS = { 10: 'TRACE', 20: 'DEBUG', 30: 'INFO', 40: 'WARN', 50: 'ERROR', 60: 'FATAL' };
// The level's colour, as ANSI styles: red for errors, yellow for warnings, muted for debug, none for info.
const levelStyle = level => (/^(err|fatal|panic|crit|alert|emerg)/i.test(level) ? '1' : /^warn/i.test(level) ? '3' : /^(debug|trace)/i.test(level) ? 'dim' : null);
const pick = (fields, keys) => keys.find(key => fields[key] !== undefined && fields[key] !== null && typeof fields[key] !== 'object');
function timeText(value, today) {
  if (typeof value === 'number') { const date = new Date(value > 1e12 ? value : value * 1000); return Number.isNaN(date.getTime()) ? String(value) : timeText(date.toISOString(), today); }
  const text = String(value);
  // The Z (or offset) stays: the clock is UTC, not the reader's local time, and kubectl's own
  // timestamps beside it say Z too.
  return today && text.startsWith(today) && /^[T ]/.test(text.slice(10, 11)) ? text.slice(11) : text;
}
const valueText = value => (typeof value === 'string' ? (/^[^\s"=]+$/.test(value) ? value : JSON.stringify(value)) : typeof value === 'object' && value !== null ? stringified(value) : String(value));
// A JSON line as "time LEVEL message key=value …" with the level's colour as a span, or null when the
// line is not a JSON object. `today` (YYYY-MM-DD) shortens a time written on that day to the clock.
export function readableJson(line, today = '') {
  const json = jsonOf(line);
  if (!json) return null;
  const { head, fields } = json;
  const timeKey = pick(fields, TIME_KEYS); const levelKey = pick(fields, LEVEL_KEYS); const messageKey = pick(fields, MESSAGE_KEYS);
  const parts = []; const spans = [];
  if (timeKey) parts.push(timeText(fields[timeKey], today));
  if (levelKey) {
    const raw = fields[levelKey]; const level = typeof raw === 'number' ? NUMERIC_LEVELS[raw] || String(raw) : String(raw).toUpperCase();
    const start = head.length + parts.reduce((total, part) => total + part.length + 1, 0);
    const style = levelStyle(level);
    if (style) spans.push({ style, start, end: start + level.length });
    parts.push(level);
  }
  if (messageKey) parts.push(String(fields[messageKey]));
  for (const [key, value] of Object.entries(fields)) {
    if (key === timeKey || key === levelKey || key === messageKey) continue;
    const text = valueText(value);
    if (text === undefined) return null;
    parts.push(`${key}=${text}`);
  }
  return { text: `${head}${parts.join(' ')}\n`, spans };
}

// ---- Since a free value, and going to a time
// A clock time today (03:12 or 03:12:30; one later than now means yesterday) or an RFC 3339 instant.
export function parseInstant(text, now = new Date()) {
  const value = text.trim();
  const clock = /^(\d{1,2}):(\d\d)(?::(\d\d))?$/.exec(value);
  if (clock) {
    const [hours, minutes, seconds] = clock.slice(1).map(part => Number(part || 0));
    if (hours > 23 || minutes > 59 || seconds > 59) return { error: 'Not a time of day.' };
    const at = new Date(now); at.setHours(hours, minutes, seconds, 0);
    const yesterday = at > now;
    if (yesterday) at.setDate(at.getDate() - 1);
    return { at, yesterday };
  }
  if (/^\d{4}-\d\d-\d\dT\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d)$/.test(value) && !Number.isNaN(Date.parse(value))) return { at: new Date(value), yesterday: false };
  return { error: 'Use a time today (03:12) or a date and time (2026-12-14T03:12:00Z).' };
}
// The Since box: a duration (2h30m, 45m, 90s) as seconds, or a time as an instant for --since-time.
export function parseSince(text, now = new Date()) {
  const value = text.trim().toLowerCase();
  const duration = /^(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$/.exec(value);
  if (value && duration) {
    const [days = 0, hours = 0, minutes = 0, seconds = 0] = duration.slice(1).map(part => Number(part || 0));
    const total = days * 86400 + hours * 3600 + minutes * 60 + seconds;
    if (total < 1) return { error: 'The duration must be at least one second.' };
    if (total > 30 * 86400) return { error: 'Logs can be asked for at most 30 days back.' };
    return { since: String(total), label: `Since ${value}` };
  }
  const instant = parseInstant(text, now);
  if (instant.error) return { error: 'Use a duration (2h30m, 45m), a time today (03:12) or a date and time (2026-12-14T03:12:00Z).' };
  if (instant.at > now) return { error: 'That time has not come yet.' };
  const clock = /^\d/.test(text.trim()) && !text.includes('T');
  return { sinceTime: instant.at.toISOString(), label: `Since ${clock ? `${instant.yesterday ? 'yesterday ' : ''}${text.trim()}` : text.trim()}`, yesterday: instant.yesterday };
}
// The first shown line stamped at or after `at` (kubectl's --timestamps, after any pod prefix): the
// offsets of its timestamp in the text, or { newest } with the latest stamp when no line is that late.
export function findLineAt(text, at) {
  const target = at.getTime(); let newest = ''; let start = 0;
  while (start < text.length) {
    let end = text.indexOf('\n', start); if (end < 0) end = text.length;
    const line = text.slice(start, Math.min(end, start + 300));
    const pod = podOf(line); const offset = pod ? pod.prefix + 1 : 0;
    const stamp = KUBECTL_TIME.exec(line.slice(offset));
    if (stamp) {
      const value = stamp[0].trim();
      if (Date.parse(value) >= target) return { start: start + offset, end: start + offset + value.length };
      newest = value;
    }
    start = end + 1;
  }
  return { newest };
}

// ---- The dock's text in several text nodes
// Appending to one big text node costs time in proportion to its length (80 ms at 255,000
// characters), so the dock appends to a small last node or starts a new one. `starts` holds each
// node's offset in the whole text, ascending; this is the node holding `offset` (an offset at the end
// of one node and the start of the next goes to the next, the end of the text to the last node).
export function chunkAt(starts, offset) {
  let low = 0; let high = starts.length - 1;
  while (low < high) { const mid = (low + high + 1) >> 1; if (starts[mid] <= offset) low = mid; else high = mid - 1; }
  return low;
}
// Text appended to the last node while it is shorter than this; a new node after.
export const CHUNK_APPEND_LIMIT = 4096;
// The text cut into pieces of at least that length, each up to the end of its line. The dock draws every
// piece as a block of its own: the browser lays a block out again as a whole whenever its text changes,
// and for lines that mix Arabic or Hebrew with Latin words that takes time in proportion to the square of
// the block's length (one more line under 16,000 of them: 1.9 s in one block, 6 ms in pieces).
export function cutLines(text, size = CHUNK_APPEND_LIMIT) {
  const pieces = [];
  for (let at = 0; at < text.length;) {
    const newline = text.indexOf('\n', at + size - 1);
    const end = newline < 0 ? text.length : newline + 1;
    pieces.push(text.slice(at, end)); at = end;
  }
  return pieces;
}

