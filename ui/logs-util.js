// Pure helpers of the log dock: the [pod/container] prefix the server puts on selector logs, include and
// exclude filters (plain text or /regex/), stable colours per pod and line splitting.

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
  return { test: line => line.toLowerCase().includes(needle) };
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
const DANGLING = /\u001b(?:\[[0-?]*[ -/]*|\][^\u0007\u001b]*)?$/;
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
export function renderLines(lines, options, styles = []) {
  let text = ''; const marks = []; const colours = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (!passes(line, options)) continue;
    const info = podOf(line);
    if (info) marks.push({ pod: info.pod, start: text.length, end: text.length + info.prefix });
    if (styles[i]) for (const span of styles[i]) colours.push({ style: span.style, start: text.length + span.start, end: text.length + span.end });
    text += line;
  }
  return { text, marks, colours };
}
// The sentence for the status line from the pods the server reported.
export function podsStatus(pods) {
  if (!pods?.length) return 'Waiting for pods…';
  const running = pods.filter(pod => pod.phase === 'Running').length;
  return `${pods.length} pod${pods.length === 1 ? '' : 's'}${running === pods.length ? '' : ` · ${running} running`}`;
}

// Containers across pods, in first-seen order.
export const containersOfPods = pods => [...new Set((pods || []).flatMap(pod => pod.containers || []))];

// The `kubectl logs` command for what the dock shows. Include and Exclude are the dock's own filters,
// not kubectl arguments, so they are left out.
const shellQuote = value => (/^[A-Za-z0-9_./:=,@-]+$/.test(value) ? value : `'${String(value).replace(/'/g, `'\\''`)}'`);
const sinceText = seconds => (seconds % 3600 === 0 ? `${seconds / 3600}h` : seconds % 60 === 0 ? `${seconds / 60}m` : `${seconds}s`);
export function kubectlLogsCommand({ context, namespace, pod, selector, container, since, sinceTime, tail, previous, timestamps, follow, pods = 0 }) {
  const args = ['kubectl'];
  if (context) args.push(`--context=${shellQuote(context)}`);
  if (namespace) args.push('-n', shellQuote(namespace));
  args.push('logs');
  if (pod) args.push(shellQuote(pod));
  else args.push('-l', shellQuote(selector || ''), '--prefix');
  if (!container || container === '*') { if (!pod || container === '*') args.push('--all-containers'); } else args.push('-c', shellQuote(container));
  if (sinceTime) args.push(`--since-time=${shellQuote(sinceTime)}`);
  else if (Number(since) > 0) args.push(`--since=${sinceText(Number(since))}`);
  // kubectl's default tail is every line for one pod but 10 for a selector.
  if (String(tail) !== '-1') args.push(`--tail=${Number(tail)}`); else if (!pod) args.push('--tail=-1');
  if (previous) args.push('--previous');
  if (timestamps) args.push('--timestamps');
  if (follow && !previous) {
    args.push('-f');
    if (!pod && pods > 5) args.push(`--max-log-requests=${pods}`);
  }
  return args.join(' ');
}
