import test from 'node:test';
import assert from 'node:assert/strict';

// A minimal DOM: renderMarkdown only creates elements, sets className, href and title, appends
// children and adds click listeners.
class FakeNode {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.className = ''; this.childNodes = []; this.listeners = {}; }
  append(...children) { for (const c of children) this.childNodes.push(typeof c === 'string' ? { text: c } : c); }
  get lastChild() { return this.childNodes.at(-1) || null; }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  get textContent() { return this.childNodes.map(c => (c instanceof FakeNode ? c.textContent : c.text)).join(''); }
}
globalThis.document = { createElement: tag => new FakeNode(tag) };
const opened = [];
globalThis.window = { open: (...args) => opened.push(args) };
const { renderMarkdown } = await import('./markdown.js');

const tags = node => node.childNodes.filter(c => c instanceof FakeNode).map(c => c.tagName);
const all = (node, out = []) => { if (node instanceof FakeNode) { out.push(node); for (const c of node.childNodes) all(c, out); } return out; };

test('blocks: headings shift down one level, fences, quotes, rules, lists and tables', () => {
  const root = renderMarkdown('# Title\n\nSome *text* and **bold**.\n\n```yaml\nkey: <b>v</b>\n```\n\n> quoted\n\n---\n\n- [x] done\n- [ ] todo\n  continued\n\n1. one\n2. two\n\n| a | b |\n|---|:--:|\n| 1 | 2 |\n| 3 |\n');
  assert.deepEqual(tags(root), ['H2', 'P', 'PRE', 'BLOCKQUOTE', 'HR', 'UL', 'OL', 'DIV']);
  assert.equal(root.childNodes[2].textContent, 'key: <b>v</b>', 'code is text, markup and all');
  const ul = root.childNodes[5];
  assert.equal(ul.childNodes[0].textContent, '☑ done');
  assert.equal(ul.childNodes[1].textContent, '☐ todo continued');
  const rows = all(root.childNodes[7]).filter(n => n.tagName === 'TR');
  assert.equal(rows.length, 3);
  assert.equal(rows[2].childNodes.length, 2, 'a short row is padded to the header width');
  assert.equal(renderMarkdown('###### six').childNodes[0].tagName, 'H6');
});

test('raw HTML is never interpreted: its text is kept, tags dropped', () => {
  const root = renderMarkdown('<p align="center"><img src="x" onerror="alert(1)">Chart <b>docs</b></p>\n<script>alert(1)</script>');
  assert.deepEqual(tags(root), ['P']);
  assert.equal(root.childNodes[0].textContent, 'Chart docs alert(1)');
  assert.ok(!all(root).some(n => ['SCRIPT', 'IMG'].includes(n.tagName)));
});

test('links open only http(s) and only externally; images become links', () => {
  opened.length = 0;
  const root = renderMarkdown('[site](https://example.com "t") [bad](javascript:alert(1)) ![logo](https://example.com/l.png) <https://a.example>');
  const links = all(root).filter(n => n.tagName === 'A');
  assert.deepEqual(links.map(a => [a.textContent, a.href, a.title]), [
    ['site', '#', 'https://example.com'], ['bad', '#', 'javascript:alert(1'], ['logo', '#', 'https://example.com/l.png'], ['https://a.example', '#', 'https://a.example'],
  ]);
  for (const a of links) a.listeners.click({ preventDefault() {} });
  assert.deepEqual(opened.map(args => args[0]), ['https://example.com', 'https://example.com/l.png', 'https://a.example']);
  assert.ok(opened.every(args => args[1] === '_blank' && args[2] === 'noopener'));
});

test('the desktop app opens links through its bridge', async () => {
  const bridged = [];
  window.rubbanDesktop = { openExternal: async url => { bridged.push(url); } };
  try {
    const [a] = all(renderMarkdown('[x](https://example.com)')).filter(n => n.tagName === 'A');
    a.listeners.click({ preventDefault() {} });
    assert.deepEqual(bridged, ['https://example.com']);
  } finally { delete window.rubbanDesktop; }
});

test('inline: code wins over emphasis, nesting works, CRLF and empty input are fine', () => {
  const p = renderMarkdown('`**not bold**` and **bold _it_**').childNodes[0];
  assert.deepEqual(tags(p), ['CODE', 'STRONG']);
  assert.equal(p.childNodes[0].textContent, '**not bold**');
  assert.deepEqual(tags(p.childNodes[2]), ['EM']);
  assert.deepEqual(tags(renderMarkdown('# a\r\n\r\ntext')), ['H2', 'P']);
  assert.equal(renderMarkdown('').childNodes.length, 0);
  assert.equal(renderMarkdown(null).childNodes.length, 0);
});

test('any input renders quickly and without throwing (chart READMEs are untrusted)', () => {
  const pieces = ['#', ' ', '\n', '*', '_', '`', '```', '~~~', '>', '|', '---', '-', '1.', '[', ']', '(', ')', '!', '<', '>', 'http://x', 'a', 'ب', '\t', '\r\n', '[ ]', ':-:'];
  let seed = 7;
  const rand = n => { seed = (seed * 1103515245 + 12345) % 2147483648; return seed % n; };
  for (let round = 0; round < 3000; round++) {
    let text = '';
    const len = rand(80);
    for (let i = 0; i < len; i++) text += pieces[rand(pieces.length)];
    assert.doesNotThrow(() => renderMarkdown(text), text);
  }
  // Pathological runs stay linear enough for a README.
  for (const big of ['*'.repeat(20000), '_a'.repeat(10000), '['.repeat(10000) + ']', '`'.repeat(5000) + 'x', '|'.repeat(5000) + '\n|--|\n' + '|x'.repeat(5000)]) {
    const start = performance.now();
    renderMarkdown(big);
    assert.ok(performance.now() - start < 1500, `slow on ${JSON.stringify(big.slice(0, 12))}…: ${Math.round(performance.now() - start)} ms`);
  }
});

// T-034: a longer fence holds shorter fences and other Markdown as text.
test('a code block ends only at a fence as long as its own', () => {
  const root = renderMarkdown('`````text\nline\n```\n~~~~\n**bold**\n`````\n\nafter');
  assert.deepEqual(tags(root), ['PRE', 'P']);
  const code = root.childNodes[0].childNodes[0];
  assert.equal(code.childNodes[0].text, 'line\n```\n~~~~\n**bold**');
});
