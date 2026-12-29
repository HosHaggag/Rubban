// What a cluster did not answer, asked again: every half minute by itself, and at once when the user asks
// for a page again. Pure: the timer is passed in by the tests.

export function createRetry({ every = 30_000, setTimer = setTimeout, clearTimer = clearTimeout } = {}) {
  const asks = new Map(); let timer = null; let stopped = false;
  const now = () => {
    clearTimer(timer); timer = null;
    const due = [...asks.values()]; asks.clear();
    for (const ask of due) ask();
  };
  return {
    // `ask` got `error` for an answer. A refusal does not change by asking again. An expired sign-in waits
    // for the user (now): asking by itself could open their browser every time.
    failed(part, ask, error) {
      if (stopped || error?.status === 403) return;
      asks.set(part, ask);
      if (error?.code !== 'credentials') timer ??= setTimer(now, every);
    },
    now,
    stop() { stopped = true; clearTimer(timer); timer = null; asks.clear(); },
  };
}
