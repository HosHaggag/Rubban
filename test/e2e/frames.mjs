// The pages inside iframes of another origin (the embedded consoles). Such a frame runs in a process
// of its own, so page.eval cannot reach it: it is a target of its own on the same connection.
import { sleep } from './cdp.mjs';

// Follows the frames of a page from now on. Call it before the page opens one.
export async function followFrames(page) {
  const frames = new Map(); // session -> what the browser says about the frame
  const { c, s } = page;
  c.on(s, 'Target.attachedToTarget', ({ sessionId, targetInfo }) => {
    if (targetInfo.type !== 'iframe') return;
    frames.set(sessionId, targetInfo);
    c.send('Runtime.enable', {}, sessionId).catch(() => { /* gone already */ });
  });
  c.on(s, 'Target.targetInfoChanged', ({ targetInfo }) => { for (const [id, info] of frames) if (info.targetId === targetInfo.targetId) frames.set(id, targetInfo); });
  c.on(s, 'Target.detachedFromTarget', ({ sessionId }) => frames.delete(sessionId));
  await page.send('Target.setAutoAttach', { autoAttach: true, waitForDebuggerOnStart: false, flatten: true });

  // The value of an expression in the frame whose address starts with origin; undefined without one.
  async function evalIn(origin, expression) {
    for (const [sessionId, info] of frames) {
      if (!info.url.startsWith(origin)) continue;
      const r = await c.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: true }, sessionId);
      if (r.exceptionDetails) throw new Error(`in ${origin}: ${r.exceptionDetails.exception?.description || r.exceptionDetails.text}`);
      return r.result.value;
    }
    return undefined;
  }
  return {
    evalIn,
    addresses: () => [...frames.values()].map(info => info.url),
    async waitIn(origin, expression, { timeout = 15000, what = expression } = {}) {
      const until = Date.now() + timeout;
      for (;;) {
        // While a document is being replaced there is nothing to ask.
        const value = await evalIn(origin, expression).catch(() => undefined);
        if (value) return value;
        if (Date.now() > until) throw new Error(`${what} did not happen in the console within ${timeout / 1000} s`);
        await sleep(100);
      }
    },
  };
}
