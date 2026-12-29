// A cluster opened while it cannot be reached (the VPN is not up yet) comes back whole when it can:
// not only the page, also the namespace list, the connection status and the sidebar's custom kinds.
// Once with Try again, once with nobody touching anything.
import { readFileSync, writeFileSync } from 'node:fs';
import { createServer, connect } from 'node:net';
import { sleep } from '../cdp.mjs';
import { freePort } from '../stack.mjs';
import { drive } from '../drive.mjs';

async function run(page, { apiUrl, kubeconfigs }) {
  const failures = []; const done = [];
  const ui = drive(page);
  // Two more contexts for the same fake API server, each behind a relay that is not started yet.
  const ports = { 'vpn-one': await freePort(), 'vpn-two': await freePort() };
  const original = readFileSync(kubeconfigs.fakeapi, 'utf8');
  const entries = Object.entries({ fakeapi: Number(new URL(apiUrl).port), ...ports });
  writeFileSync(kubeconfigs.fakeapi, JSON.stringify({ apiVersion: 'v1', kind: 'Config', 'current-context': 'fakeapi',
    clusters: entries.map(([name, port]) => ({ name, cluster: { server: `http://127.0.0.1:${port}` } })),
    contexts: entries.map(([name]) => ({ name, context: { cluster: name, user: name } })), users: entries.map(([name]) => ({ name, user: {} })) }));
  const relays = [];
  const vpnUp = name => new Promise(resolve => {
    const relay = createServer(socket => { const api = connect(Number(new URL(apiUrl).port), '127.0.0.1'); for (const [from, to] of [[socket, api], [api, socket]]) { from.on('error', () => to.destroy()); from.pipe(to); } });
    relays.push(relay); relay.listen(ports[name], '127.0.0.1', resolve);
  });
  const look = () => page.eval(`({ cluster: document.querySelector('#context-switcher .context-name')?.textContent, status: document.querySelector('#connection-status').textContent, dot: document.querySelector('#connection-dot').className.replace('connection-dot ', ''), namespaces: document.querySelector('#namespace').options.length, custom: document.querySelectorAll('#navigation .nav-children[aria-label="Custom Resources"] > .nav-item').length, rows: document.querySelectorAll('#main tbody tr').length, error: document.querySelector('#main .error-state h2')?.textContent || '' })`);
  const whole = seen => seen.status === 'Cluster connected · live' && seen.dot === 'connected' && seen.namespaces > 1 && seen.custom > 1 && seen.rows > 1 && !seen.error;

  async function check(label, name, { timeout, act = async () => {} }) {
    try {
      await page.press('Control+t'); await ui.click('#switcher-list .switcher-main strong', name);
      await ui.until(look, seen => seen.cluster === name);
      await ui.openView('Pods');
      const down = await ui.until(look, seen => /reach/.test(seen.error) && /reach/.test(seen.status), { timeout: 20000 });
      if (!/reach/.test(down.error) || !/reach/.test(down.status) || down.dot !== 'error') throw new Error(`before the VPN is up it should say the cluster cannot be reached: ${JSON.stringify(down)}`);
      await vpnUp(name); await act();
      const up = await ui.until(look, whole, { timeout });
      if (!whole(up)) throw new Error(`${timeout / 1000} s after the VPN came up: ${JSON.stringify(up)}`);
      done.push(label);
    } catch (error) { failures.push(`[reconnect] ${label}: ${error.message}`); }
  }
  try {
    await ui.until(async () => { await page.click('#reload-contexts'); await sleep(700); await page.press('Control+t'); await page.waitFor('#switcher-list .switcher-main'); const names = await page.eval(`[...document.querySelectorAll('#switcher-list .switcher-main strong')].map(node => node.textContent)`); await page.press('Escape'); return names; }, names => names.includes('vpn-two'), { timeout: 15000 });
    await ui.click('#navigation .nav-group', 'Custom Resources');
    await check('with Try again', 'vpn-one', { timeout: 10000, act: () => ui.click('#main .error-state button', 'Try again') });
    await check('by itself', 'vpn-two', { timeout: 40000 });
  } finally {
    writeFileSync(kubeconfigs.fakeapi, original);
    await page.click('#reload-contexts').catch(() => {});
    for (const relay of relays) relay.close();
  }
  return { failures, done };
}

export const scenarios = [{ name: 'reconnect', run }];
