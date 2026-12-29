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

async function run(page, { url, apiUrl }) {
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

  await step('all containers of a pod with six of them', async () => {
    const names = ['c1', 'c2', 'c3', 'c4', 'c5', 'c6'];
    const pod = { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'six-00001', namespace: 'ns-02', labels: { app: 'six' } }, spec: { nodeName: 'node-000', containers: names.map(name => ({ name, image: 'x' })) }, status: { phase: 'Running' } };
    await fetch(`${apiUrl}/api/v1/namespaces/ns-02/pods`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(pod) });
    try { await openLogs(page, { context: 'fakeapi', namespace: 'ns-02', pod: 'six-00001', containers: names, container: '*' }); } catch { fail(`the dock shows ${JSON.stringify(await page.eval(`${OUTPUT}.textContent.slice(0, 200)`))}`); return; }
    const missing = await page.eval(`${JSON.stringify(names)}.filter(name => !${OUTPUT}.textContent.includes('/' + name + '] '))`);
    if (missing.length) fail(`no line of ${missing.join(', ')}`);
  });

  await step('a workload over the limit says how many containers are not followed', async () => {
    for (let i = 0; i < 12; i++) {
      const pod = { apiVersion: 'v1', kind: 'Pod', metadata: { name: `wide-${String(i).padStart(2, '0')}`, namespace: 'ns-02', labels: { app: 'wide' } }, spec: { nodeName: 'node-000', containers: [{ name: 'api', image: 'x' }, { name: 'istio-proxy', image: 'x' }] }, status: { phase: 'Running' } };
      const res = await fetch(`${apiUrl}/api/v1/namespaces/ns-02/pods`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(pod) });
      if (!res.ok) throw new Error(`the fake API server refused a pod: HTTP ${res.status}`);
    }
    await openLogs(page, { context: 'fakeapi', namespace: 'ns-02', selector: 'app=wide', title: 'Deployment wide' });
    const pods = `new Set([...${OUTPUT}.textContent.matchAll(/^\\[(wide-\\d+)\\//gm)].map(m => m[1])).size`;
    try { await page.waitForFunction(`${pods} === 12`, { timeout: 15000 }); } catch { fail(`lines of ${await page.eval(pods)} of 12 pods are shown`); }
    const status = await page.eval(`document.querySelector('#dock-status').textContent`);
    if (status !== '12 pods · 4 containers not followed') fail(`the status says "${status}"`);
    const titles = await page.eval(`[...document.querySelectorAll('${DOCK} .log-chip')].filter(chip => /Not followed: istio-proxy/.test(chip.title)).length`);
    if (titles !== 4) fail(`${titles} chips name the container that is not followed, not 4`);
  });

  // A stream of ten lines a second in a pod's log, with the focus elsewhere, as after a click in a row's menu.
  const startStream = () => page.eval(`(() => { let n = 0; __feed(Array.from({ length: 300 }, () => 'INFO old line ' + n++ + '\\n').join('')); clearInterval(window.__stream); window.__stream = setInterval(() => __feed('INFO new line ' + n++ + '\\n'), 100); document.activeElement?.blur(); })()`);
  const place = () => page.eval(`(() => { const o = ${OUTPUT}; const box = o.getBoundingClientRect(); return { above: Math.round(o.scrollHeight - o.clientHeight - o.scrollTop), follow: [...document.querySelectorAll('${DOCK} .dock-toggle')].find(l => l.textContent.trim() === 'Follow').querySelector('input').checked, x: box.left + box.width / 2, y: box.top + box.height / 2, bar: box.right - 5, thumb: box.bottom - 24 }; })()`);

  await step('the wheel and the scroll bar stop Follow without a click in the log', async () => {
    await openLogs(page, POD); await takeOver(page); await startStream(); await sleep(500);
    let at = await place();
    if (!at.follow || at.above > 40) throw new Error(`the log does not follow its newest line before the test (${JSON.stringify(at)})`);
    await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: at.x, y: at.y });
    await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: at.x, y: at.y, deltaX: 0, deltaY: 100, modifiers: 0 });
    await sleep(300);
    if (!(await place()).follow) fail('turning the wheel down at the end of the log stops Follow');
    await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: at.x, y: at.y, deltaX: 0, deltaY: -300 });
    await sleep(1200);
    at = await place();
    if (at.follow || at.above < 200) fail(`after the wheel went up the log is back ${at.above} px from its end, Follow ${at.follow ? 'on' : 'off'}`);
    await page.eval(`[...document.querySelectorAll('${DOCK} .dock-toggle')].find(l => l.textContent.trim() === 'Follow').querySelector('input').click(); document.activeElement?.blur()`);
    await sleep(500);
    if ((await place()).above > 40) fail('Follow, ticked again, does not go to the newest line');
    const thumb = { x: at.bar, y: at.thumb, button: 'left', buttons: 1 };
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', ...thumb, clickCount: 1 });
    for (let dy = 10; dy <= 60; dy += 10) { await page.send('Input.dispatchMouseEvent', { type: 'mouseMoved', ...thumb, y: thumb.y - dy }); await sleep(40); }
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...thumb, y: thumb.y - 60, buttons: 0, clickCount: 1 });
    await sleep(800);
    at = await place();
    if (at.follow || at.above < 200) fail(`after the scroll bar was dragged up the log is ${at.above} px from its end, Follow ${at.follow ? 'on' : 'off'}`);
    await page.eval('clearInterval(window.__stream)');
  });

  await step('the matches shown are those of the tab in front', async () => {
    const marks = () => page.eval(`(() => { const output = ${OUTPUT}; const count = name => { const all = [...(CSS.highlights.get(name) || [])]; return [all.filter(r => output.contains(r.startContainer)).length, all.length]; }; return { match: count('rubban-log-match'), current: count('rubban-log-current'), text: document.querySelector('${DOCK} .dock-search-count').textContent }; })()`);
    const find = async text => { await page.type(`${DOCK} input[aria-label="Search logs"]`, text, { clear: true }); await sleep(300); };
    const tab = async back => { const n = await page.count('#dock-tabs .dock-tab'); await page.click(`#dock-tabs .dock-tab:nth-child(${n - back}) .dock-tab-title`); await sleep(200); };
    await openLogs(page, POD); await takeOver(page);
    await page.eval(`(() => { window.__first = window.__feed; __first('apple 1\\napple 2\\n'); })()`); await find('apple');
    await openLogs(page, { ...POD, pod: 'app-3-7c66c444db-00003', namespace: 'ns-03', containers: ['app-3'] }); await takeOver(page);
    await page.eval(`__feed('pear 1\\npear 2\\npear 3\\n')`); await find('pear');
    await page.eval(`__first('apple 3\\n')`); await sleep(700); // the hidden tab searches again
    let seen = await marks();
    if (seen.match.join() !== '3,3' || seen.current.join() !== '1,1') fail(`a line in the hidden tab takes the marks away: ${JSON.stringify(seen)}`);
    await tab(1); seen = await marks();
    if (seen.match.join() !== '3,3' || seen.current.join() !== '1,1' || !/ \/ 3$/.test(seen.text)) fail(`back on the first tab its matches are not marked: ${JSON.stringify(seen)}`);
    await tab(0);
    await page.click(`#dock-tabs .dock-tab:nth-child(${await page.count('#dock-tabs .dock-tab') - 1}) .dock-tab-close`); await sleep(200);
    seen = await marks();
    if (seen.match.join() !== '3,3') fail(`closing the hidden tab takes the marks away: ${JSON.stringify(seen)}`);
  });

  return { failures, done };
}

export const scenarios = [{ name: 'log-dock', run }];
