import test from 'node:test';
import assert from 'node:assert/strict';
import { podOf, parseFilter, passes, createPodColors, splitLines, renderLines, podsStatus, containersOfPods } from './logs-util.js';

test('the pod prefix is parsed, other lines have none', () => {
  assert.deepEqual(podOf('[web-1/app] GET /healthz 200\n'), { pod: 'web-1', container: 'app', prefix: 11 });
  assert.equal(podOf('[web-1/app] x'.slice(0, 5)), null);
  assert.equal(podOf('plain line'), null);
  assert.equal(podOf('[rubban] Following the first 20 containers'), null);
  assert.equal(podOf('[a b/c] no spaces in names'), null);
  assert.equal(podOf('2026-01-01T00:00:00Z [web-1/app] later in the line'), null);
});

test('filters: substring is case-insensitive, /regex/ is a regular expression, invalid ones report an error', () => {
  assert.equal(parseFilter('   '), null);
  assert.equal(parseFilter('Health').test('GET /healthz'), true);
  assert.equal(parseFilter('health').test('GET /metrics'), false);
  const re = parseFilter('/^\\[web-\\d\\] .*(ERROR|WARN)/');
  assert.equal(re.test('[web-1] x ERROR boom'), true);
  assert.equal(re.test('[db-1] x ERROR boom'), false);
  assert.equal(parseFilter('/error/i').test('an ERROR'), true);
  assert.equal(parseFilter('/error/g').test('error'), true, 'g and y flags are dropped so test() has no state');
  assert.equal(parseFilter('/error/g').test('error') && parseFilter('/(/').error !== undefined, true);
  assert.match(parseFilter('/(/').error, /./);
  assert.equal(parseFilter('a/b').test('xa/bx'), true, 'a slash inside plain text is plain text');
});

test('include and exclude combine; an exclude wins; broken filters are ignored', () => {
  const line = '[web-1/app] GET /healthz 200\n';
  assert.equal(passes(line, {}), true);
  assert.equal(passes(line, { include: parseFilter('get') }), true);
  assert.equal(passes(line, { include: parseFilter('post') }), false);
  assert.equal(passes(line, { exclude: parseFilter('healthz') }), false);
  assert.equal(passes(line, { include: parseFilter('get'), exclude: parseFilter('healthz') }), false);
  assert.equal(passes(line, { include: parseFilter('/(/'), exclude: parseFilter('/(/') }), true);
});

test('lines of a hidden pod are dropped, lines without a prefix never are', () => {
  const hidden = new Set(['web-2']);
  assert.equal(passes('[web-2/app] x\n', { hidden }), false);
  assert.equal(passes('[web-1/app] x\n', { hidden }), true);
  assert.equal(passes('[rubban] note\n', { hidden }), true);
});

test('colours are handed out in order and stay with their pod', () => {
  const colors = createPodColors(3);
  assert.deepEqual(['a', 'b', 'c', 'd', 'a', 'c'].map(pod => colors.indexOf(pod)), [0, 1, 2, 0, 0, 2]);
  assert.deepEqual(colors.known(), ['a', 'b', 'c', 'd']);
  assert.equal(createPodColors().indexOf('x'), 0);
});

test('chunks are split into whole lines, the unfinished rest is carried', () => {
  let state = splitLines('', 'one\ntwo\nthr');
  assert.deepEqual(state, { lines: ['one\n', 'two\n'], styles: [null, null], rest: 'thr' });
  state = splitLines(state.rest, 'ee\nfour');
  assert.deepEqual(state, { lines: ['three\n'], styles: [null], rest: 'four' });
  assert.deepEqual(splitLines('', 'no newline'), { lines: [], styles: [], rest: 'no newline' });
  assert.deepEqual(splitLines('', '\n\n'), { lines: ['\n', '\n'], styles: [null, null], rest: '' });
});

test('rendering keeps the lines that pass and marks the pod prefixes by offset', () => {
  const lines = ['[web-1/app] a\n', '[web-2/app] healthz\n', 'plain\n', '[web-1/app] b\n'];
  const { text, marks } = renderLines(lines, { exclude: parseFilter('healthz') });
  assert.equal(text, '[web-1/app] a\nplain\n[web-1/app] b\n');
  assert.deepEqual(marks, [{ pod: 'web-1', start: 0, end: 11 }, { pod: 'web-1', start: 20, end: 31 }]);
  assert.equal(text.slice(marks[1].start, marks[1].end), '[web-1/app]');
});

test('status line and container list from the pods the server reported', () => {
  assert.equal(podsStatus([]), 'Waiting for pods…');
  assert.equal(podsStatus(undefined), 'Waiting for pods…');
  assert.equal(podsStatus([{ phase: 'Running' }, { phase: 'Running' }, { phase: 'Running' }]), '3 pods');
  assert.equal(podsStatus([{ phase: 'Running' }]), '1 pod');
  assert.equal(podsStatus([{ phase: 'Running' }, { phase: 'Pending' }]), '2 pods · 1 running');
  assert.deepEqual(containersOfPods([{ containers: ['app', 'sidecar'] }, { containers: ['app'] }, {}]), ['app', 'sidecar']);
});

test('colour codes are removed, so search and Include filters see the words (T-017)', async () => {
  const { stripAnsi } = await import('./logs-util.js');
  const raw = '\u001b[32mINFO\u001b[0m \u001b[2m00:33\u001b[0m worker 1 processed batch 33\n';
  const { lines } = splitLines('', raw);
  assert.deepEqual(lines, ['INFO 00:33 worker 1 processed batch 33\n']);
  assert.equal(passes(lines[0], { include: parseFilter('INFO 00:33 worker') }), true);
  assert.equal(stripAnsi('\u001b[1;38;5;196mERROR\u001b[m disk \u001b]0;title\u0007full\u001b[K'), 'ERROR disk full');
  assert.equal(stripAnsi('plain [32m text'), 'plain [32m text', 'brackets without an escape stay');
  const split = splitLines('', 'a \u001b[3');
  assert.equal(split.rest, 'a \u001b[3', 'a sequence cut by the chunk waits in the rest');
  assert.deepEqual(splitLines(split.rest, '1mred\u001b[0m\n').lines, ['a red\n']);
  assert.equal(stripAnsi('waiting \u001b[3'), 'waiting ', 'an unfinished line shown after a pause drops its cut sequence');
});

test('ANSI colours: codes removed, colours kept as ranges of the clean text', async () => {
  const { parseAnsi, ANSI_STYLES } = await import('./logs-util.js');
  const span = (style, start, end) => ({ style, start, end });
  assert.deepEqual(parseAnsi('plain\n'), { text: 'plain\n', spans: [] });
  // A typical logger line: level coloured, a dim timestamp, reset.
  assert.deepEqual(parseAnsi('\u001b[32mINFO\u001b[0m \u001b[2m00:33\u001b[0m done\n'), { text: 'INFO 00:33 done\n', spans: [span('2', 0, 4), span('dim', 5, 10)] });
  // Bright colours share the basic token; bold with a colour is the colour, bold alone is 'bold'; 22 ends bold, not the colour.
  assert.deepEqual(parseAnsi('\u001b[91mE\u001b[1;34mB\u001b[22mC\u001b[39m \u001b[1mS\u001b[m').spans, [span('1', 0, 1), span('4', 1, 3), span('bold', 4, 5)]);
  // 256 and true colour, backgrounds and reverse are dropped cleanly with their arguments.
  assert.deepEqual(parseAnsi('\u001b[38;5;196mx\u001b[48;2;10;20;30;33my\u001b[7mz\u001b[0m'), { text: 'xyz', spans: [span('3', 1, 3)] });
  // Cursor moves, erase, window titles and hyperlinks leave no text and no colour.
  assert.deepEqual(parseAnsi('\u001b[2K\u001b[1Gup \u001b]0;title\u0007\u001b]8;;http://x\u001b\\\\link\u001b]8;;\u001b\\\\'), { text: 'up \\link\\', spans: [] });
  // Adjacent ranges of one style merge.
  assert.deepEqual(parseAnsi('\u001b[31ma\u001b[31mb').spans, [span('1', 0, 2)]);
  for (const s of parseAnsi('\u001b[30ma\u001b[35mb\u001b[36mc\u001b[37md').spans) assert.ok(ANSI_STYLES.includes(s.style));
});

test('a colour code split across two frames is parsed once the line is complete', () => {
  const first = splitLines('', '[web-1/app] \u001b[3');
  assert.deepEqual(first.lines, []);
  const second = splitLines(first.rest, '1mfailed\u001b[0m ok\nnext\n');
  assert.deepEqual(second.lines, ['[web-1/app] failed ok\n', 'next\n']);
  assert.deepEqual(second.styles, [[{ style: '1', start: 12, end: 18 }], null]);
});

test('rendering moves each line\'s colours to their offset in the shown text, skipping filtered lines', () => {
  const lines = ['skip me\n', '[a/c] \u001b[33mwarn\u001b[0m x\n'].map(raw => splitLines('', raw));
  const { text, marks, colours } = renderLines(lines.map(l => l.lines[0]), { exclude: parseFilter('skip') }, lines.map(l => l.styles[0]));
  assert.equal(text, '[a/c] warn x\n');
  assert.deepEqual(marks, [{ pod: 'a', start: 0, end: 5 }]);
  assert.deepEqual(colours, [{ style: '3', start: 6, end: 10 }]);
  assert.equal(text.slice(colours[0].start, colours[0].end), 'warn');
});

test('Copy as kubectl: the command for what the dock shows', async () => {
  const { kubectlLogsCommand } = await import('./logs-util.js');
  assert.equal(kubectlLogsCommand({ context: 'prod-eu', namespace: 'shop', pod: 'api-7c9-x', container: 'app', since: '3600', tail: '500', timestamps: true, follow: true }),
    'kubectl --context=prod-eu -n shop logs api-7c9-x -c app --since=1h --tail=500 --timestamps -f');
  // One container: no -c; all containers of a pod; previous never follows; every line is kubectl's default for a pod.
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', container: '', tail: '-1', follow: true }), 'kubectl --context=c -n n logs p -f');
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', container: '*', since: '900', tail: '100', previous: true, follow: true }), 'kubectl --context=c -n n logs p --all-containers --since=15m --tail=100 --previous');
  // A selector: prefixed, all containers, kubectl's default tail of 10 overridden, more streams than 5 allowed.
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', selector: 'app=web,tier in (a,b)', container: '*', tail: '-1', follow: true, pods: 8 }),
    "kubectl --context=c -n n logs -l 'app=web,tier in (a,b)' --prefix --all-containers --tail=-1 -f --max-log-requests=8");
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', selector: 'app=web', container: 'app', tail: '500', follow: false, pods: 8 }), 'kubectl --context=c -n n logs -l app=web --prefix -c app --tail=500');
  // Odd values are quoted for the shell; a time instead of a duration.
  assert.equal(kubectlLogsCommand({ context: "it's mine", namespace: 'n', pod: 'p', sinceTime: '2026-12-15T03:12:00Z', tail: '500' }), "kubectl --context='it'\\''s mine' -n n logs p --since-time=2026-12-15T03:12:00Z --tail=500");
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', since: '90', tail: '500' }), 'kubectl --context=c -n n logs p --since=90s --tail=500');
});
