import test from 'node:test';
import assert from 'node:assert/strict';
import { parseCron, nextRun, previousRun, validTimeZone } from './cron.js';

const iso = d => d?.toISOString() ?? null;
const at = text => new Date(text);

test('fields: lists, ranges, steps, names, macros; invalid schedules are refused', () => {
  assert.deepEqual(parseCron('*/15 9-17 * * MON-FRI').minutes, [0, 15, 30, 45]);
  assert.deepEqual(parseCron('5/20 * * * *').minutes, [5, 25, 45]);
  assert.deepEqual([...parseCron('0 0 * JAN,jul *').months].sort((a, b) => a - b), [1, 7]);
  assert.ok(parseCron('0 0 * * 7').weekdays.has(0), '7 is Sunday too');
  assert.deepEqual(parseCron('@hourly').minutes, [0]);
  assert.ok(parseCron('@Daily'));
  for (const bad of ['', '* * * *', '60 * * * *', '* 24 * * *', '* * 0 * *', '* * * 13 *', '*/0 * * * *', '5-1 * * * *', '* * * FOO *', '1-2-3 * * * *', '@every 5m']) assert.equal(parseCron(bad), null, bad);
});

test('next and previous runs in UTC', () => {
  const from = at('2026-10-21T10:07:30Z');
  assert.equal(iso(nextRun('*/15 * * * *', from)), '2026-10-21T10:15:00.000Z');
  assert.equal(iso(previousRun('*/15 * * * *', from)), '2026-10-21T10:00:00.000Z');
  assert.equal(iso(nextRun('0 3 * * *', from)), '2026-10-22T03:00:00.000Z');
  assert.equal(iso(previousRun('0 10 * * *', at('2026-10-21T10:00:00Z'))), '2026-10-21T10:00:00.000Z', 'a run at the very moment counts as previous');
  assert.equal(iso(nextRun('0 10 * * *', at('2026-10-21T10:00:00Z'))), '2026-10-22T10:00:00.000Z');
});

test('month ends and impossible dates', () => {
  assert.equal(iso(nextRun('0 0 31 * *', at('2026-04-15T00:00:00Z'))), '2026-05-31T00:00:00.000Z', 'April has no 31st');
  assert.equal(iso(nextRun('0 0 29 2 *', at('2026-03-01T00:00:00Z'))), '2028-02-29T00:00:00.000Z');
  assert.equal(nextRun('0 0 30 2 *', at('2026-01-01T00:00:00Z')), null, '30 February never comes');
  assert.equal(previousRun('0 0 31 11 *', at('2026-01-01T00:00:00Z')), null);
  // Day of month and day of week both restricted: either matches (Kubernetes and standard cron).
  assert.equal(iso(nextRun('0 12 13 * FRI', at('2026-11-01T00:00:00Z'))), '2026-11-06T12:00:00.000Z');
  // One of them a star: both must match.
  assert.equal(iso(nextRun('0 12 * * FRI', at('2026-11-01T00:00:00Z'))), '2026-11-06T12:00:00.000Z');
  assert.equal(iso(nextRun('0 12 13 * *', at('2026-11-01T00:00:00Z'))), '2026-11-13T12:00:00.000Z');
});

test('time zones and daylight saving time', () => {
  assert.ok(validTimeZone('Asia/Riyadh')); assert.ok(!validTimeZone('Mars/Olympus'));
  assert.equal(nextRun('0 0 * * *', at('2026-01-01T00:00:00Z'), 'Mars/Olympus'), null);
  assert.equal(iso(nextRun('0 9 * * *', at('2026-12-14T00:00:00Z'), 'Asia/Riyadh')), '2026-12-14T06:00:00.000Z');
  // Berlin, 29 March 2026: 02:00 CET jumps to 03:00 CEST. 02:30 does not exist and runs at 03:30 CEST.
  assert.equal(iso(nextRun('30 2 * * *', at('2026-03-28T12:00:00Z'), 'Europe/Berlin')), '2026-03-29T01:30:00.000Z');
  assert.equal(iso(nextRun('30 2 * * *', at('2026-03-29T02:00:00Z'), 'Europe/Berlin')), '2026-03-30T00:30:00.000Z');
  // Berlin, 25 October 2026: 03:00 CEST goes back to 02:00 CET. 02:30 happens twice; the first counts, once.
  assert.equal(iso(nextRun('30 2 * * *', at('2026-10-24T12:00:00Z'), 'Europe/Berlin')), '2026-10-25T00:30:00.000Z');
  assert.equal(iso(nextRun('30 2 * * *', at('2026-10-25T00:30:00Z'), 'Europe/Berlin')), '2026-10-26T01:30:00.000Z');
  // 01:10Z is 02:10 CET, the second time 02:xx comes round; 02:00 counts at its first occurrence (00:00Z).
  assert.equal(iso(previousRun('0 * * * *', at('2026-10-25T01:10:00Z'), 'Europe/Berlin')), '2026-10-25T00:00:00.000Z');
  // New York, 8 March 2026: hourly runs keep going across the gap.
  assert.equal(iso(nextRun('0 * * * *', at('2026-03-08T06:30:00Z'), 'America/New_York')), '2026-03-08T07:00:00.000Z');
});

test('the cases the old format.js evaluator was tested with', () => {
  const from = at('2026-10-21T10:07:30Z');
  assert.equal(iso(nextRun('*/15 * * * *', from)), '2026-10-21T10:15:00.000Z');
  assert.equal(iso(nextRun('0 3 * * *', from)), '2026-10-22T03:00:00.000Z');
  assert.equal(iso(nextRun('@hourly', from)), '2026-10-21T11:00:00.000Z');
  assert.equal(iso(nextRun('0 0 * * 1-5', at('2026-10-23T12:00:00Z'))), '2026-10-26T00:00:00.000Z', 'Friday noon → Monday');
  assert.equal(iso(nextRun('0 9 * * *', from, 'Asia/Riyadh')), '2026-10-22T06:00:00.000Z', '09:00 Riyadh is 06:00 UTC');
  assert.equal(nextRun('not a cron', from), null);
});

test('a stepped day field is a restriction: with a weekday either one matches, as in the controller (D-006)', () => {
  // 2026-12-15 is a Tuesday. "*/2" days are the 1st, 3rd, … 31st; weekday 1 is Monday.
  assert.equal(iso(nextRun('0 0 */2 * 1', at('2026-12-15T12:00:00Z'))), '2026-12-17T00:00:00.000Z', 'the 17th is odd, so it runs although it is a Thursday');
  assert.equal(iso(nextRun('0 0 * */2 1', at('2026-12-15T12:00:00Z'))), '2027-01-04T00:00:00.000Z', 'a stepped month is not a day field: Mondays of odd months');
  assert.equal(iso(nextRun('0 0 */1 * 1', at('2026-12-15T12:00:00Z'))), '2026-12-21T00:00:00.000Z', '*/1 is still every day, so the weekday alone decides');
  assert.equal(iso(nextRun('0 0 ? * 1', at('2026-12-15T12:00:00Z'))), '2026-12-21T00:00:00.000Z');
});
