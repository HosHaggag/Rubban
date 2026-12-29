import test from 'node:test';
import assert from 'node:assert/strict';
import { podOf, parseFilter, passes, createPodColors, splitLines, renderLines, shownText, readableJson, podsStatus, podUnread, containersOfPods } from './logs-util.js';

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
  assert.equal(podsStatus([{ phase: 'Running', unread: ['istio-proxy'] }, { phase: 'Running', unread: ['app', 'istio-proxy'] }, { phase: 'Failed' }]), '3 pods · 2 running · 3 containers not followed');
  assert.equal(podsStatus([{ phase: 'Running', unread: ['app'] }]), '1 pod · 1 container not followed');
  // A pod is marked when nothing of what the dock asks for is followed.
  const pod = { containers: ['app', 'istio-proxy'], unread: ['istio-proxy'] };
  assert.deepEqual([podUnread(pod), podUnread(pod, '*'), podUnread(pod, 'istio-proxy'), podUnread(pod, 'app'), podUnread({ ...pod, unread: pod.containers }), podUnread({ containers: [] }), podUnread(undefined)], [false, false, true, false, true, false, false]);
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
  // All containers of a pod: kubectl follows five of them unless told otherwise.
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', container: '*', tail: '500', follow: true, containers: 6 }), 'kubectl --context=c -n n logs p --all-containers --tail=500 -f --max-log-requests=6');
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', container: '*', tail: '500', follow: true, containers: 5 }), 'kubectl --context=c -n n logs p --all-containers --tail=500 -f');
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', container: 'app', tail: '500', follow: true, containers: 6 }), 'kubectl --context=c -n n logs p -c app --tail=500 -f');
  // Odd values are quoted for the shell; a time instead of a duration.
  assert.equal(kubectlLogsCommand({ context: 'prod eu', namespace: 'n', pod: 'p', sinceTime: '2026-12-15T03:12:00Z', tail: '500' }), "kubectl '--context=prod eu' -n n logs p --since-time=2026-12-15T03:12:00Z --tail=500");
  // A context name from someone else's kubeconfig that would end the quotes in PowerShell or run a second
  // line in any shell: nothing is copied, the reason is shown (shell.js).
  for (const context of ["it's mine", 'a\u2019; Remove-Item -Recurse ~; \u2019', 'a\nkubectl delete ns prod']) {
    assert.throws(() => kubectlLogsCommand({ context, namespace: 'n', pod: 'p', tail: '500' }), /Not copied: the context name/);
  }
  assert.throws(() => kubectlLogsCommand({ context: 'c', namespace: 'n', selector: "app='x'", tail: '500' }), /Not copied: the selector/);
  assert.equal(kubectlLogsCommand({ context: 'c', namespace: 'n', pod: 'p', since: '90', tail: '500' }), 'kubectl --context=c -n n logs p --since=90s --tail=500');
});

test('readable JSON lines: time, level, message, then the other fields', async () => {
  const { readableJson } = await import('./logs-util.js');
  const line = '{"ts":"2026-12-15T10:00:03.007Z","level":"warn","msg":"request served","path":"/api/orders/2","status":404,"duration_ms":5,"user":"ضيف","ctx":{"id":"a b"},"ok":true,"none":null}\n';
  const shown = readableJson(line, '2026-12-15');
  assert.equal(shown.text, '10:00:03.007Z WARN request served path=/api/orders/2 status=404 duration_ms=5 user=ضيف ctx={"id":"a b"} ok=true none=null\n');
  assert.deepEqual(shown.spans, [{ style: '3', start: 14, end: 18 }]);
  // Another day keeps its date; a pod prefix and kubectl's timestamp stay in front.
  const prefixed = readableJson('[api-1/app] 2026-12-15T10:00:04.100000000Z {"time":"2026-12-14T23:59:59Z","severity":"ERROR","message":"disk full","note":"has space"}\n', '2026-12-15');
  assert.equal(prefixed.text, '[api-1/app] 2026-12-15T10:00:04.100000000Z 2026-12-14T23:59:59Z ERROR disk full note="has space"\n');
  assert.equal(prefixed.text.slice(prefixed.spans[0].start, prefixed.spans[0].end), 'ERROR');
  assert.equal(prefixed.spans[0].style, '1');
  // pino: numeric level and epoch milliseconds; debug is muted, info has no colour.
  const pino = readableJson('{"level":20,"time":1765792800000,"pid":7,"msg":"cache warm"}', '2025-12-15');
  assert.equal(pino.text, '10:00:00.000Z DEBUG cache warm pid=7\n');
  assert.equal(pino.spans[0].style, 'dim');
  assert.deepEqual(readableJson('{"level":"info","msg":"up"}').spans, []);
  // Not JSON objects: shown as they are.
  for (const other of ['plain text\n', '{not json}\n', '[1,2]\n', '"string"\n', '{"a":1} trailing\n']) assert.equal(readableJson(other), null, other);
  // No well-known keys: fields only.
  assert.equal(readableJson('{"a":1,"b":"x"}\n').text, 'a=1 b=x\n');
});

test('Include and Exclude take field=value for JSON lines, and still match text', () => {
  const json = '[web-1/app] {"level":"error","status":500,"req":{"method":"POST"}}\n';
  assert.equal(parseFilter('status=500').test(json), true);
  assert.equal(parseFilter('LEVEL=Error').test(json.replace('"level"', '"LEVEL"')), true, 'values compare without case');
  assert.equal(parseFilter('req.method=post').test(json), true, 'nested fields by path');
  assert.equal(parseFilter('status=404').test(json), false);
  assert.equal(parseFilter('status=404').test('GET /x status=404 1ms\n'), true, 'logfmt text still matches as text');
  assert.equal(passes(json, { exclude: parseFilter('level=error') }), false);
});

test('readable JSON keeps a 4 MB buffer quick to redraw', async () => {
  const { readableJson } = await import('./logs-util.js');
  const buffer = run => Array.from({ length: 20000 }, (_, i) => `{"ts":"2026-12-15T10:00:${String(i % 60).padStart(2, '0')}.000Z","level":"${i % 7 ? 'info' : 'warn'}","msg":"request served","path":"/api/orders/${i}","run":${run},"status":200,"duration_ms":${i % 90},"trace":"${'f'.repeat(120)}"}\n`);
  const view = line => readableJson(line, '2026-12-15');
  // CPU time of this process, not the clock, and a run over the limit is repeated on new lines: other
  // work on the machine does not count against it.
  const cpuMs = work => { const before = process.cpuUsage(); work(); const used = process.cpuUsage(before); return (used.user + used.system) / 1000; };
  let first = Infinity; let again = Infinity;
  for (let run = 0; run < 1 || ((first >= 1500 || again >= 1000) && run < 6); run++) {
    const lines = buffer(run);
    assert.ok(lines.join('').length > 4000000);
    first = Math.min(first, cpuMs(() => renderLines(lines, {}, [], view)));
    again = Math.min(again, cpuMs(() => renderLines(lines, { include: parseFilter('orders/1') }, [], view)));
  }
  // Generous bounds for a slow CI machine; on this laptop the first draw takes about a tenth of this.
  assert.ok(first < 1500, `first draw ${first} ms`);
  assert.ok(again < 1000, `redraw ${again} ms`);
});

test('Since takes a duration, a time today or an instant; Go to time finds the first line at or after it', async () => {
  const { parseSince, parseInstant, findLineAt } = await import('./logs-util.js');
  const now = new Date(2026, 11, 15, 10, 0, 0); // local time
  assert.deepEqual(parseSince('2h30m', now), { since: '9000', label: 'Since 2h30m' });
  assert.deepEqual(parseSince('1d', now), { since: '86400', label: 'Since 1d' });
  assert.match(parseSince('0s', now).error, /at least one second/);
  assert.match(parseSince('31d', now).error, /30 days/);
  const morning = parseSince('03:12', now);
  assert.equal(new Date(morning.sinceTime).getTime(), new Date(2026, 11, 15, 3, 12).getTime());
  assert.equal(morning.label, 'Since 03:12');
  // A time later than now is yesterday's, and says so.
  const late = parseSince('23:40', now);
  assert.equal(new Date(late.sinceTime).getTime(), new Date(2026, 11, 14, 23, 40).getTime());
  assert.equal(late.label, 'Since yesterday 23:40');
  assert.deepEqual(parseSince('2026-12-14T03:12:00Z', now), { sinceTime: '2026-12-14T03:12:00.000Z', label: 'Since 2026-12-14T03:12:00Z', yesterday: false });
  assert.match(parseSince('2027-01-01T00:00:00Z', now).error, /not come yet/);
  for (const bad of ['', 'soon', '25:00', '3h foo', '2026-12-14 03:12']) assert.ok(parseSince(bad, now).error, bad);
  assert.equal(parseInstant('03:12:30', now).at.getSeconds(), 30);

  const text = 'no stamp\n[api-1/app] 2026-12-15T07:00:00.123456789Z first\n[api-2/app] 2026-12-15T07:05:00Z second\n2026-12-15T07:06:00Z third\n';
  const found = findLineAt(text, new Date('2026-12-15T07:01:00Z'));
  assert.equal(text.slice(found.start, found.end), '2026-12-15T07:05:00Z');
  assert.equal(text.slice(findLineAt(text, new Date('2026-12-15T07:00:00Z')).start).slice(0, 10), '2026-12-15', 'at counts as after');
  assert.deepEqual(findLineAt(text, new Date('2026-12-15T08:00:00Z')), { newest: '2026-12-15T07:06:00Z' });
  assert.deepEqual(findLineAt('plain\n', new Date()), { newest: '' });
});

test('hostile log lines: unfinished sequences keep the newline, deep JSON shows as written, the memo stays bounded', async () => {
  const { parseAnsi, splitLines, readableJson, renderLines, parseFilter, jsonOf, jsonMemoSize } = await import('./logs-util.js');
  // A hyperlink or title that never ends, and a colour cut short, at the end of a line: the line still ends.
  assert.equal(parseAnsi('a\u001b]8;;https://example.com\n').text, 'a\n');
  assert.equal(parseAnsi('a\u001b[3\n').text, 'a\n');
  assert.deepEqual(splitLines('', 'x\u001b]0;title\nnext\n').lines, ['x\n', 'next\n']);
  assert.equal(renderLines(splitLines('', 'one\u001b]0;t\ntwo\n').lines, {}).text, 'one\ntwo\n');
  // JSON.parse takes 20,000 levels; JSON.stringify of them throws. Neither the readable view nor a field
  // filter may throw: the line shows as written and matches as text.
  const deep = `{"msg":"hi","a":${'['.repeat(20000)}${']'.repeat(20000)}}\n`;
  assert.equal(readableJson(deep), null);
  assert.equal(renderLines([deep], { include: parseFilter('a=x') }).text, '');
  assert.equal(renderLines([deep], { include: parseFilter('msg=hi') }).text, deep);
  // Markup is text: nothing in the readable form is interpreted.
  assert.equal(readableJson('{"msg":"<img src=x onerror=alert(1)>"}\n').text, '<img src=x onerror=alert(1)>\n');
  // 200 KB lines that leave the buffer do not pile up in the memo.
  const filler = 'x'.repeat(200_000);
  for (let i = 0; i < 200; i++) jsonOf(`{"n":${i},"f":"${filler}"}`);
  assert.ok(jsonMemoSize().chars <= 16 * 1024 * 1024, `${jsonMemoSize().chars} chars held`);
});

test('the dock text in chunks: the node holding an offset', async () => {
  const { chunkAt } = await import('./logs-util.js');
  const starts = [0, 10, 25, 25, 40];
  assert.deepEqual([0, 9, 10, 24, 25, 39, 40, 99].map(offset => chunkAt(starts, offset)), [0, 0, 1, 1, 3, 3, 4, 4]);
  assert.equal(chunkAt([0], 0), 0);
});

test('the dock text is cut at line ends only, nothing is lost and no piece grows past its last line', async () => {
  const { cutLines, CHUNK_APPEND_LIMIT } = await import('./logs-util.js');
  assert.deepEqual(cutLines('one\ntwo\nthree\nfour\n', 5), ['one\ntwo\n', 'three\n', 'four\n']);
  assert.deepEqual(cutLines('one\ntwo\n', 4), ['one\n', 'two\n'], 'a line that ends exactly at the size ends the piece');
  assert.deepEqual(cutLines('\n\n\nx', 2), ['\n\n', '\nx'], 'blank lines stay, an unfinished last line too');
  assert.deepEqual(cutLines(''), []);
  // A line longer than the size is never cut: a block of the dock starts and ends with a line.
  assert.deepEqual(cutLines(`a\n${'b'.repeat(50)}\nc\n`, 10).map(piece => piece.length), [53, 2]);
  const lines = Array.from({ length: 9000 }, (_, i) => `2026-12-28T10:00:00Z INFO تم تحديث الطلب رقم ${i} للمستخدم ahmed@example.com خلال ${i % 40}ms\n`);
  const pieces = cutLines(lines.join(''));
  assert.equal(pieces.join(''), lines.join(''));
  assert.ok(pieces.every(piece => piece.endsWith('\n')));
  assert.ok(pieces.slice(0, -1).every(piece => piece.length >= CHUNK_APPEND_LIMIT) && pieces.every(piece => piece.length < CHUNK_APPEND_LIMIT + 120));
});

test('Copy shown lines copies what is shown: readable JSON when that view is on, raw otherwise (S2)', () => {
  const lines = ['{"ts":"2026-12-15T03:00:00Z","level":"error","msg":"payment failed","order":42}\n', 'plain text line\n'];
  const view = line => readableJson(line, '2026-12-15');
  const options = { include: [], exclude: [] };
  const readable = shownText(lines, options, view);
  assert.ok(readable.includes('payment failed') && !readable.includes('"msg"'), readable);
  assert.ok(readable.includes('plain text line'));
  assert.equal(shownText(lines, options, null), lines.join(''));
});
