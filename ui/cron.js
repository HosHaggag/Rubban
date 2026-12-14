// Kubernetes CronJob schedules: five fields (minute hour day-of-month month day-of-week) with lists,
// ranges, steps, month and weekday names, the @hourly-style macros, and spec.timeZone through Intl.
// Pure. The CronJob controller evaluates a schedule in its own time zone when spec.timeZone is unset;
// that is UTC on nearly every cluster, so UTC is what is used then.
//
// Times that do not exist on the wall clock (the hour skipped when DST starts) run as Go's time.Date
// normalises them: 02:30 in a skipped hour is 03:30. A wall time that happens twice (when DST ends)
// runs at its first occurrence.

const MACROS = { '@yearly': '0 0 1 1 *', '@annually': '0 0 1 1 *', '@monthly': '0 0 1 * *', '@weekly': '0 0 * * 0', '@daily': '0 0 * * *', '@midnight': '0 0 * * *', '@hourly': '0 * * * *' };
const MONTHS = ['JAN', 'FEB', 'MAR', 'APR', 'MAY', 'JUN', 'JUL', 'AUG', 'SEP', 'OCT', 'NOV', 'DEC'];
const DAYS = ['SUN', 'MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT'];
const MINUTE = 60_000;
const DAY = 86_400_000;
const SEARCH_DAYS = 366 * 8; // a 29 February on a given weekday can be years away

function field(text, min, max, names) {
  const value = token => {
    const upper = token.toUpperCase();
    const named = names ? names.indexOf(upper) : -1;
    if (named >= 0) return named + (names === MONTHS ? 1 : 0);
    if (!/^\d+$/.test(token)) return NaN;
    return Number(token);
  };
  const out = new Set();
  for (const part of text.split(',')) {
    const [range, stepText, extra] = part.split('/');
    if (extra !== undefined || range === '') return null;
    const step = stepText === undefined ? 1 : /^\d+$/.test(stepText) ? Number(stepText) : NaN;
    let start = min; let end = max;
    if (range !== '*' && range !== '?') {
      const [a, b, more] = range.split('-');
      if (more !== undefined) return null;
      start = value(a); end = b === undefined ? (stepText !== undefined ? max : start) : value(b);
    }
    if (![start, end, step].every(Number.isFinite) || step < 1 || start < min || end > max || start > end) return null;
    for (let v = start; v <= end; v += step) out.add(names === DAYS && v === 7 ? 0 : v);
  }
  return out;
}

// parseCron returns the parsed schedule, or null when the text is not one Kubernetes accepts.
export function parseCron(schedule) {
  let text = String(schedule ?? '').trim();
  text = MACROS[text.toLowerCase()] || text;
  const parts = text.split(/\s+/);
  if (parts.length !== 5) return null;
  const [mi, h, dom, mo, dow] = parts;
  const minutes = field(mi, 0, 59); const hours = field(h, 0, 23); const days = field(dom, 1, 31);
  const months = field(mo, 1, 12, MONTHS); const weekdays = field(dow, 0, 7, DAYS);
  if (!minutes || !hours || !days || !months || !weekdays) return null;
  // As the controller's parser (robfig/cron) has it: a field is unrestricted when one of its parts is
  // * or ? with no step above 1. "*/2" is a restriction, so with a weekday it means either one.
  const star = f => f.split(',').some(part => /^[*?](\/0*1)?$/.test(part));
  return { minutes: [...minutes].sort((a, b) => a - b), hours: [...hours].sort((a, b) => a - b), days, months, weekdays, domStar: star(dom), dowStar: star(dow) };
}

// ---- wall clock in a time zone ------------------------------------------------------------------
const formats = new Map();
function formatter(timeZone) {
  if (!formats.has(timeZone)) formats.set(timeZone, new Intl.DateTimeFormat('en-US', { timeZone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' }));
  return formats.get(timeZone);
}
// The wall-clock minute of an instant, as a UTC timestamp of the same fields.
function wallOf(ms, timeZone) {
  if (timeZone === 'UTC') return Math.floor(ms / MINUTE) * MINUTE;
  const p = {};
  for (const part of formatter(timeZone).formatToParts(new Date(ms))) p[part.type] = part.value;
  return Date.UTC(Number(p.year), Number(p.month) - 1, Number(p.day), Number(p.hour) % 24, Number(p.minute));
}
// The instant at which the wall clock shows `wall` (a UTC timestamp of the wall fields).
function instantOf(wall, timeZone) {
  if (timeZone === 'UTC') return wall;
  const offsetAt = ms => wallOf(ms, timeZone) - Math.floor(ms / MINUTE) * MINUTE;
  const before = offsetAt(wall - DAY); const after = offsetAt(wall + DAY);
  const valid = [...new Set([before, after])].map(offset => wall - offset).filter(t => wallOf(t, timeZone) === wall);
  if (valid.length) return Math.min(...valid);
  return wall - before; // skipped by DST: Go moves it forward by the gap
}

// Is the time zone one Intl knows (Kubernetes accepts IANA names only)?
export function validTimeZone(timeZone) {
  if (!timeZone) return true;
  try { formatter(timeZone); return true; } catch { return false; }
}

function dayMatches(cron, wallDay) {
  const d = new Date(wallDay);
  if (!cron.months.has(d.getUTCMonth() + 1)) return false;
  const dom = cron.days.has(d.getUTCDate()); const dow = cron.weekdays.has(d.getUTCDay());
  // Standard cron (and Kubernetes): when both fields are restricted, either one matching is enough.
  return cron.domStar || cron.dowStar ? dom && dow : dom || dow;
}

function search(schedule, from, timeZone, direction) {
  const cron = typeof schedule === 'string' ? parseCron(schedule) : schedule;
  const zone = timeZone || 'UTC';
  if (!cron || !validTimeZone(zone)) return null;
  const at = from instanceof Date ? from.getTime() : Number(from);
  const startWall = wallOf(at, zone);
  const startDay = Math.floor(startWall / DAY) * DAY;
  const times = [];
  for (const h of cron.hours) for (const m of cron.minutes) times.push((h * 60 + m) * MINUTE);
  if (direction < 0) times.reverse();
  for (let i = 0; i <= SEARCH_DAYS; i++) {
    const day = startDay + direction * i * DAY;
    if (!dayMatches(cron, day)) continue;
    for (const offset of times) {
      const t = instantOf(day + offset, zone);
      if (direction > 0 ? t > at : t <= at) return new Date(t);
    }
  }
  return null;
}

// The first run strictly after `from`.
export const nextRun = (schedule, from = new Date(), timeZone = '') => search(schedule, from, timeZone, 1);
// The last run at or before `from`.
export const previousRun = (schedule, from = new Date(), timeZone = '') => search(schedule, from, timeZone, -1);
