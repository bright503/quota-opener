const fields = [
  ['minute', 0, 59],
  ['hour', 0, 23],
  ['dayOfMonth', 1, 31],
  ['month', 1, 12],
  ['dayOfWeek', 0, 7],
];
const weekdays = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const formatters = new Map();

function parseField(expression, [name, min, max]) {
  const values = new Set();

  for (const item of expression.split(',')) {
    const match = /^(\*|\d+(?:-\d+)?)(?:\/(\d+))?$/.exec(item);
    if (!match) {
      throw new Error(`${name}: invalid cron item ${JSON.stringify(item)}; use integers, ranges, or wildcards`);
    }

    const [, base, stepText] = match;
    const step = stepText === undefined ? 1 : Number(stepText);
    if (!Number.isSafeInteger(step) || step <= 0) {
      throw new Error(`${name}: step must be a positive integer in ${JSON.stringify(item)}`);
    }
    if (stepText !== undefined && base !== '*' && !base.includes('-')) {
      throw new Error(`${name}: a step requires a range or wildcard in ${JSON.stringify(item)}`);
    }

    let start = min;
    let end = max;
    if (base !== '*') {
      const [first, last = first] = base.split('-');
      start = Number(first);
      end = Number(last);
    }
    if (start < min || start > max || end < min || end > max) {
      throw new Error(`${name}: values must be between ${min} and ${max} in ${JSON.stringify(item)}`);
    }
    if (start > end) {
      throw new Error(`${name}: range start exceeds end in ${JSON.stringify(item)}`);
    }

    for (let value = start; value <= end; value += step) {
      values.add(name === 'dayOfWeek' && value === 7 ? 0 : value);
    }
  }

  return { values, wildcard: expression.startsWith('*') };
}

export function parseCronExpression(expression) {
  if (typeof expression !== 'string') {
    throw new Error('Cron expression must be a string with 5 fields');
  }
  const items = expression.trim().split(/\s+/);
  if (items.length !== fields.length) {
    throw new Error(`Expected 5 cron fields, got ${expression.trim() ? items.length : 0}`);
  }
  return Object.fromEntries(fields.map((field, index) => [field[0], parseField(items[index], field)]));
}

export function getZonedDateParts(date, timeZone) {
  if (!formatters.has(timeZone)) {
    formatters.set(timeZone, new Intl.DateTimeFormat('en-US', {
      timeZone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      weekday: 'short',
      hourCycle: 'h23',
    }));
  }

  const parts = Object.fromEntries(formatters.get(timeZone).formatToParts(date).map(
    ({ type, value }) => [type, value],
  ));
  const { year, month, day, hour, minute, weekday } = parts;
  return {
    year: Number(year),
    month: Number(month),
    day: Number(day),
    hour: Number(hour),
    minute: Number(minute),
    dayOfWeek: weekdays.indexOf(weekday),
    minuteKey: `${year.padStart(4, '0')}-${month}-${day} ${hour}:${minute}`,
  };
}

export function matchesCron(cron, parts) {
  if (!cron.minute.values.has(parts.minute) || !cron.hour.values.has(parts.hour) ||
      !cron.month.values.has(parts.month)) {
    return false;
  }

  const dayMatches = cron.dayOfMonth.values.has(parts.day);
  const weekdayMatches = cron.dayOfWeek.values.has(parts.dayOfWeek);
  if (cron.dayOfMonth.wildcard || cron.dayOfWeek.wildcard) {
    return dayMatches && weekdayMatches;
  }
  return dayMatches || weekdayMatches;
}
