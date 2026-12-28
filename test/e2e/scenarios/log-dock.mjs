// The log dock, where only a browser can tell: what a line costs once the dock is full, and what the text
// looks like and copies as. The scenario opens the logs of a fake pod, ends the stream and hands the dock
// lines of its own through the same socket object, so every run sees the same text.
import { sleep } from '../cdp.mjs';

const POD = { context: 'fakeapi', namespace: 'ns-02', pod: 'app-2-7c66c444db-00002', containers: ['app-2'] };
const DOCK = '#dock .dock-session.logs:not(.hidden)';
const OUTPUT = `document.querySelector('${DOCK} .log-output')`;

// Lines as an Arabic service writes them: whole Latin ones between sentences with ids, times and addresses inside.
const MIXED = `(from, count) => Array.from({ length: count }, (_, k) => { const i = from + k; const at = '2026-12-28T10:' + String((i / 60 | 0) % 60).padStart(2, '0') + ':' + String(i % 60).padStart(2, '0') + 'Z '; return at + (i % 2 ? 'INFO GET /api/orders/' + i + ' 200 ' + (3 + i % 40) + 'ms trace=' + (i * 7919).toString(16) : 'INFO تم تحديث الطلب رقم ' + i + ' للمستخدم ahmed@example.com بنجاح خلال ' + (3 + i % 40) + 'ms من العنوان 10.0.0.' + (i % 250)) + '\\n'; }).join('')`;

async function openLogs(page, target) {
  await page.eval(`(async () => {
    if (!window.__sockets) { window.__sockets = []; window.WebSocket = class extends WebSocket { constructor(...args) { super(...args); window.__sockets.push(this); } }; }
    const { hooks } = await import('/kit.js'); hooks.openLogs(${JSON.stringify(target)});
  })()`);
  await page.waitForFunction(`/INFO /.test(${OUTPUT}?.textContent || '')`, { timeout: 20000 });
}
// The stream ends, the dock stays: window.__feed(text) is what it gets from here on.
async function takeOver(page) {
  await page.eval(`(() => { const socket = window.__sockets.at(-1); socket.close(); window.__feed = text => socket.dispatchEvent(new MessageEvent('message', { data: text })); })()`);
  await page.waitForFunction(`/Stream ended/.test(document.querySelector('#dock-status').textContent)`, { timeout: 10000 });
}

async function run(page, { url }) {
  const failures = []; const done = [];
  const fail = text => failures.push(`[log-dock] ${text}`);
  const step = async (label, check) => { try { const before = failures.length; await check(); if (failures.length === before) done.push(label); } catch (error) { fail(`${label}: ${error.message}`); } };

  await openLogs(page, POD);
  await takeOver(page);

  await step('a line under a long Arabic log is drawn at once', async () => {
    const times = await page.eval(`(() => { const mixed = ${MIXED}; __feed(mixed(0, 12000)); const times = []; for (let i = 0; i < 5; i++) { const at = performance.now(); __feed(mixed(12000 + i, 1)); void ${OUTPUT}.scrollHeight; times.push(Math.round(performance.now() - at)); } return times.sort((a, b) => a - b); })()`);
    // 5 ms on a laptop; more than a second, for every line, while the text was laid out as one block.
    if (times[2] > 150) fail(`with 12,000 lines of Arabic and Latin text in the dock, one more line takes ${times[2]} ms of the window`);
  });

  await step('its rows and what a selection copies are the lines', async () => {
    await page.eval(`${OUTPUT}.classList.remove('wrap')`);
    await page.eval(`__feed('\\n\\nan unfinished line')`); await sleep(500); // shown after 300 ms without its newline
    await page.eval(`__feed(' ends here\\nlast\\n')`);
    const seen = await page.eval(`(() => {
      const output = ${OUTPUT}; const text = output.textContent; const nodes = document.createTreeWalker(output, NodeFilter.SHOW_TEXT);
      const first = nodes.nextNode(); let last = first; while (nodes.nextNode()) last = nodes.currentNode;
      const top = (node, at) => { const range = new Range(); range.setStart(node, at); range.setEnd(node, at + 1); return range.getBoundingClientRect().top; };
      const rowHeight = top(first, first.data.indexOf('\\n') + 1) - top(first, 0);
      getSelection().selectAllChildren(output); const copied = getSelection().toString(); getSelection().removeAllRanges();
      return { rows: Math.round((top(last, last.data.lastIndexOf('last')) - top(first, 0)) / rowHeight) + 1, lines: text.split('\\n').length - 1, copied: copied.trimEnd() === text.trimEnd(), joined: text.endsWith('\\n\\nan unfinished line ends here\\nlast\\n') };
    })()`);
    if (seen.rows !== seen.lines) fail(`${seen.lines} lines are drawn in ${seen.rows} rows`);
    if (!seen.copied) fail('selecting the whole log copies other text than its lines');
    if (!seen.joined) fail('the end of an unfinished line is not shown behind its beginning');
  });

  await step('copied lines are preformatted where they are pasted with their formatting', async () => {
    await page.c.send('Browser.grantPermissions', { permissions: ['clipboardReadWrite', 'clipboardSanitizedWrite'], origin: new URL(url).origin });
    const tags = await page.eval(`(async () => {
      const node = document.createTreeWalker(${OUTPUT}, NodeFilter.SHOW_TEXT).nextNode(); const second = node.data.indexOf('\\n') + 1;
      const range = new Range(); range.setStart(node, 0); range.setEnd(node, node.data.indexOf('\\n', second));
      getSelection().removeAllRanges(); getSelection().addRange(range); document.execCommand('copy'); getSelection().removeAllRanges();
      const [item] = await navigator.clipboard.read(); const html = await (await item.getType('text/html')).text();
      return [...new DOMParser().parseFromString(html, 'text/html').body.children].map(e => e.tagName).join(' ');
    })()`);
    if (tags !== 'PRE') fail(`two copied lines are pasted as <${tags}>, which joins them in a mail or a document`);
  });

  return { failures, done };
}

export const scenarios = [{ name: 'log-dock', run }];
