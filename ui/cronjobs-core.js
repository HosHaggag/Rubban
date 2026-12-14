// What a CronJob did last, whether it missed a run, and why it does not run. Pure.
import { parseCron, nextRun, previousRun, validTimeZone } from './cron.js';
import { formatDuration } from './format.js';

const MINUTE = 60_000;
const time = value => { const t = Date.parse(value); return Number.isFinite(t) ? t : NaN; };
// "4h 57m", but "6d" rather than "6d 16s".
const span = ms => formatDuration(ms, { parts: ms >= 86_400_000 ? 1 : 2 });

// The last run from the CronJob's status: running (a Job is active), succeeded (the last success is
// the last schedule), failed (scheduled later than the last success and no longer active) or never.
export function lastRun(cronJob) {
  const status = cronJob?.status || {};
  const scheduled = time(status.lastScheduleTime); const succeeded = time(status.lastSuccessfulTime);
  if ((status.active || []).length) return { state: 'running', at: scheduled };
  if (!Number.isFinite(scheduled)) return { state: Number.isFinite(succeeded) ? 'succeeded' : 'never', at: succeeded };
  if (Number.isFinite(succeeded) && succeeded >= scheduled) return { state: 'succeeded', at: succeeded };
  return { state: 'failed', at: scheduled };
}

export function lastRunText(cronJob, now = Date.now()) {
  const run = lastRun(cronJob);
  const ago = Number.isFinite(run.at) ? `${span(Math.max(0, now - run.at))} ago` : '';
  return run.state === 'running' ? `Running, started ${ago}` : run.state === 'succeeded' ? `Succeeded ${ago}` : run.state === 'failed' ? `Failed ${ago}` : 'Never ran';
}

export const nextRunOf = (cronJob, now = Date.now()) => (cronJob?.spec?.suspend ? null : nextRun(cronJob?.spec?.schedule, now, cronJob?.spec?.timeZone || ''));

// A CronJob that is not suspended and whose last expected run did not start: late by more than the
// larger of five minutes and its startingDeadlineSeconds. null when it is on time.
export function missedRun(cronJob, now = Date.now()) {
  if (!cronJob?.spec || cronJob.spec.suspend) return null;
  const expected = previousRun(cronJob.spec.schedule, now, cronJob.spec.timeZone || '');
  if (!expected) return null;
  const created = time(cronJob.metadata?.creationTimestamp);
  if (Number.isFinite(created) && created > expected.getTime()) return null;
  const last = time(cronJob.status?.lastScheduleTime);
  if (Number.isFinite(last) && last >= expected.getTime()) return null;
  const allowance = Math.max(5 * MINUTE, (cronJob.spec.startingDeadlineSeconds || 0) * 1000);
  const late = now - expected.getTime();
  return late > allowance ? { expected, late, last: Number.isFinite(last) ? new Date(last) : null } : null;
}

const jobFailed = job => (job.status?.conditions || []).find(c => c.type === 'Failed' && c.status === 'True');
const ownedBy = (job, cronJob) => (job.metadata?.ownerReferences || []).some(ref => ref.kind === 'CronJob' && (ref.uid ? ref.uid === cronJob.metadata?.uid : ref.name === cronJob.metadata?.name));

// The Diagnosis of a CronJob. jobs: the Jobs of its namespace; events: its own events.
export function diagnoseCronJob(cronJob, { jobs = [], events = [], now = Date.now() } = {}) {
  const findings = [];
  const spec = cronJob?.spec || {};
  if (!parseCron(spec.schedule)) findings.push({ tone: 'bad', code: 'cron-invalid', title: 'The schedule is not valid', text: `\`${spec.schedule || ''}\` is not a schedule Kubernetes accepts, so it never runs.`, hints: ['Five fields: minute, hour, day of month, month, day of week (or a macro such as @hourly).'], actions: ['yaml'] });
  else if (!validTimeZone(spec.timeZone)) findings.push({ tone: 'bad', code: 'cron-timezone', title: 'The time zone is not known', text: `spec.timeZone \`${spec.timeZone}\` is not a time zone name, so it never runs.`, hints: ['Use an IANA name such as `Europe/Berlin` or `Asia/Riyadh`.'], actions: ['yaml'] });
  if (spec.suspend) findings.push({ tone: 'warn', code: 'cron-suspended', title: 'Suspended', text: 'spec.suspend is true: no new runs start; a run already going continues.', hints: ['Resume it when it should run again.'], actions: ['resume'] });
  const mine = jobs.filter(job => ownedBy(job, cronJob));
  const active = new Set((cronJob.status?.active || []).map(ref => ref.name));
  if (spec.concurrencyPolicy === 'Forbid' && active.size) {
    const job = mine.find(j => active.has(j.metadata?.name));
    const started = time(job?.status?.startTime);
    const next = nextRun(spec.schedule, now, spec.timeZone || '');
    const prev = previousRun(spec.schedule, now, spec.timeZone || '');
    // Only a run that has outlived at least one scheduled start is blocking anything.
    if (Number.isFinite(started) && prev && started < prev.getTime()) findings.push({ tone: 'warn', code: 'cron-forbid', title: 'An old run blocks new ones', text: `Job ${job.metadata.name} has been running for ${formatDuration(now - started)}, and concurrencyPolicy: Forbid skips every run while it is active${next ? `; the next start (${next.toISOString().slice(11, 16)} UTC) is skipped too unless it ends` : ''}.`, hints: ['Find out why that run takes so long (its logs), stop it, or set activeDeadlineSeconds on the job template so a stuck run ends.'], actions: ['events'], open: { resource: 'jobs', item: job, label: `Open Job ${job.metadata.name}` } });
  }
  const missed = events.filter(e => e.reason === 'TooManyMissedTimes' || /too many missed start times/i.test(e.message || '')).sort((a, b) => time(b.lastTimestamp || b.eventTime) - time(a.lastTimestamp || a.eventTime))[0];
  if (missed) findings.push({ tone: 'bad', code: 'cron-missed', title: 'Too many missed start times', text: missed.message, hints: ['The controller stopped counting missed runs and will not start this one until the next schedule. Set or lower spec.startingDeadlineSeconds, and check the controller and the cluster clock.'], actions: ['events', 'yaml'] });
  const newest = mine.filter(j => Number.isFinite(time(j.metadata?.creationTimestamp))).sort((a, b) => time(b.metadata.creationTimestamp) - time(a.metadata.creationTimestamp))[0];
  const failed = newest && jobFailed(newest);
  if (failed) findings.push({ tone: 'bad', code: 'cron-last-failed', title: 'The last run failed', text: `Job ${newest.metadata.name}: ${failed.reason ? `${failed.reason}: ` : ''}${failed.message || 'failed'}.`, hints: ['Its pods\' logs say why. Suspend the CronJob if the next runs would fail the same way.'], actions: ['events', ...(spec.suspend ? [] : ['suspend'])], open: { resource: 'jobs', item: newest, label: `Open Job ${newest.metadata.name}` } });
  const late = missedRun(cronJob, now);
  if (late && !missed && !findings.some(f => f.code === 'cron-forbid')) findings.push({ tone: 'warn', code: 'cron-late', title: 'Missed its last run', text: `A run was due ${formatDuration(late.late)} ago${late.last ? `; the last one started ${formatDuration(now - late.last.getTime())} ago` : ''}.`, hints: ['Its events and the controller\'s say why; a startingDeadlineSeconds that is too short also makes the controller skip late runs.'], actions: ['events'] });
  const rank = { bad: 0, warn: 1 };
  return findings.sort((a, b) => rank[a.tone] - rank[b.tone]);
}
