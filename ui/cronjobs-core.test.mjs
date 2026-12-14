import test from 'node:test';
import assert from 'node:assert/strict';
import { lastRun, lastRunText, missedRun, diagnoseCronJob } from './cronjobs-core.js';

const NOW = Date.parse('2026-12-14T22:07:00Z');
const ago = minutes => new Date(NOW - minutes * 60_000).toISOString();
const cronJob = (spec = {}, status = {}) => ({ metadata: { name: 'report', namespace: 'jobs', uid: 'cj-1', creationTimestamp: ago(60 * 24 * 30) }, spec: { schedule: '0 * * * *', concurrencyPolicy: 'Allow', ...spec }, status });

test('last run: running, succeeded, failed, never', () => {
  assert.equal(lastRun(cronJob({}, { active: [{ name: 'report-1' }], lastScheduleTime: ago(7) })).state, 'running');
  assert.equal(lastRun(cronJob({}, { lastScheduleTime: ago(67), lastSuccessfulTime: ago(66) })).state, 'succeeded');
  assert.equal(lastRun(cronJob({}, { lastScheduleTime: ago(7), lastSuccessfulTime: ago(67) })).state, 'failed');
  assert.equal(lastRun(cronJob()).state, 'never');
  assert.equal(lastRunText(cronJob({}, { lastScheduleTime: ago(7), lastSuccessfulTime: ago(67) }), NOW), 'Failed 7m ago');
  assert.equal(lastRunText(cronJob({}, { lastScheduleTime: ago(6 * 24 * 60 + 0.3), lastSuccessfulTime: ago(7 * 24 * 60) }), NOW), 'Failed 6d ago');
});

test('a missed run counts after the larger of 5 minutes and startingDeadlineSeconds', () => {
  // Hourly: due at 22:00, now 22:07.
  assert.ok(missedRun(cronJob({}, { lastScheduleTime: ago(67) }), NOW));
  assert.equal(missedRun(cronJob({}, { lastScheduleTime: ago(7) }), NOW), null, 'it ran');
  assert.equal(missedRun(cronJob({ startingDeadlineSeconds: 600 }, { lastScheduleTime: ago(67) }), NOW), null, 'still inside its starting deadline');
  assert.equal(missedRun(cronJob({ suspend: true }, { lastScheduleTime: ago(67) }), NOW), null);
  assert.equal(missedRun({ ...cronJob({}, {}), metadata: { name: 'new', creationTimestamp: ago(3) } }, NOW), null, 'created after the run was due');
});

test('diagnosis: suspended, Forbid with an old run, too many missed starts, last run failed', () => {
  const job = (name, minutes, failed) => ({ metadata: { name, namespace: 'jobs', creationTimestamp: ago(minutes), ownerReferences: [{ kind: 'CronJob', name: 'report', uid: 'cj-1' }] }, status: { startTime: ago(minutes), ...(failed ? { conditions: [{ type: 'Failed', status: 'True', reason: 'BackoffLimitExceeded', message: 'Job has reached the specified backoff limit' }] } : {}) } });
  assert.deepEqual(diagnoseCronJob(cronJob({ suspend: true }), { now: NOW }).map(f => f.code), ['cron-suspended']);
  assert.deepEqual(diagnoseCronJob(cronJob({ suspend: true }), { now: NOW })[0].actions, ['resume'], 'the card offers Resume');
  const forbid = diagnoseCronJob(cronJob({ concurrencyPolicy: 'Forbid' }, { active: [{ name: 'report-29001' }], lastScheduleTime: ago(187) }), { jobs: [job('report-29001', 187)], now: NOW });
  assert.equal(forbid[0].code, 'cron-forbid');
  assert.match(forbid[0].text, /Job report-29001 has been running for 3h 7m/);
  assert.equal(forbid[0].open.item.metadata.name, 'report-29001');
  const missed = diagnoseCronJob(cronJob({}, { lastScheduleTime: ago(60 * 30) }), { events: [{ reason: 'TooManyMissedTimes', type: 'Warning', message: 'too many missed start times: 101. Set or decrease .spec.startingDeadlineSeconds or check clock skew', lastTimestamp: ago(1) }], now: NOW });
  assert.deepEqual(missed.map(f => f.code), ['cron-missed']);
  const failed = diagnoseCronJob(cronJob({}, { lastScheduleTime: ago(7), lastSuccessfulTime: ago(67) }), { jobs: [job('report-29100', 7, true), job('report-29099', 67)], now: NOW });
  assert.equal(failed[0].code, 'cron-last-failed'); assert.ok(failed[0].actions.includes('suspend'), 'the card offers Suspend'); assert.match(failed[0].text, /report-29100: BackoffLimitExceeded/);
  assert.deepEqual(diagnoseCronJob(cronJob({ schedule: '61 * * * *' }), { now: NOW }).map(f => f.code), ['cron-invalid']);
  assert.deepEqual(diagnoseCronJob(cronJob({}, { lastScheduleTime: ago(7), lastSuccessfulTime: ago(6) }), { now: NOW }), []);
});
