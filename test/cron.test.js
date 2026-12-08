import assert from 'node:assert/strict';
import test from 'node:test';
import { getZonedDateParts, matchesCron, parseCronExpression } from '../src/cron.js';

function matches(expression, timestamp) {
  return matchesCron(parseCronExpression(expression), getZonedDateParts(new Date(timestamp), 'UTC'));
}

test('parses lists, ranges, wildcards, steps, and single values with whitespace', () => {
  const schedule = '  0,10-20/5\t*/6  1-3  1,12  *  ';
  assert.equal(matches(schedule, '2026-12-02T06:15:00Z'), true);
  assert.equal(matches(schedule, '2026-01-01T00:00:00Z'), true);
  assert.equal(matches(schedule, '2026-12-02T06:14:00Z'), false);
  assert.equal(matches(schedule, '2026-12-02T07:15:00Z'), false);
  assert.equal(matches(schedule, '2026-12-04T06:15:00Z'), false);
  assert.equal(matches(schedule, '2026-11-02T06:15:00Z'), false);
});

test('treats 0 and 7 as Sunday, including in lists and range endpoints', () => {
  for (const day of ['0', '7', '0,7', '5-7/2']) {
    assert.equal(matches(`0 0 * * ${day}`, '2026-12-06T00:00:00Z'), true);
    assert.equal(matches(`0 0 * * ${day}`, '2026-12-07T00:00:00Z'), false);
  }
});

test('uses OR for two restricted days and AND for fields starting with a wildcard', () => {
  const schedule = '0 6 1 * 1';
  assert.equal(matches(schedule, '2026-12-01T06:00:00Z'), true);
  assert.equal(matches(schedule, '2026-12-07T06:00:00Z'), true);
  assert.equal(matches(schedule, '2026-12-08T06:00:00Z'), false);
  assert.equal(matches(schedule, '2026-12-07T07:00:00Z'), false);
  assert.equal(matches('0 6 * * 1', '2026-12-01T06:00:00Z'), false);
  assert.equal(matches('0 6 1 * *', '2026-12-07T06:00:00Z'), false);
  assert.equal(matches('0 6 */2 * 1', '2026-12-07T06:00:00Z'), true);
  assert.equal(matches('0 6 */2 * 1', '2026-12-01T06:00:00Z'), false);
});

test('rejects invalid cron fields with field-specific errors', () => {
  const invalid = [
    [null, /string.*5 fields/i], ['', /5 cron fields/], ['0 0 * *', /5 cron fields/],
    ['0 0 0 * * *', /5 cron fields/], ['60 * * * *', /minute.*0 and 59/],
    ['* 24 * * *', /hour.*0 and 23/], ['* * 0 * *', /dayOfMonth.*1 and 31/],
    ['* * * 13 *', /month.*1 and 12/], ['* * * * 8', /dayOfWeek.*0 and 7/],
    ['9-2 * * * *', /minute.*start exceeds end/], ['*/0 * * * *', /minute.*positive integer/],
    ['*/-2 * * * *', /minute.*invalid/], ['1.5 * * * *', /minute.*invalid/],
    ['*/1.5 * * * *', /minute.*invalid/], ['5/2 * * * *', /minute.*requires a range/],
    ['5,,6 * * * *', /minute.*invalid/], ['* * * * Mon', /dayOfWeek.*invalid/],
  ];
  for (const [expression, error] of invalid) {
    assert.throws(() => parseCronExpression(expression), error, String(expression));
  }
});

test('formats zoned dates across day boundaries and daylight saving time', () => {
  const instant = new Date('2026-01-04T16:05:34Z');
  assert.deepEqual(getZonedDateParts(instant, 'Asia/Shanghai'), {
    year: 2026, month: 1, day: 5, hour: 0, minute: 5, dayOfWeek: 1, minuteKey: '2026-01-05 00:05',
  });
  assert.equal(getZonedDateParts(instant, 'America/New_York').minuteKey, '2026-01-04 11:05');
  const before = new Date('2026-03-08T06:59:59Z');
  const after = new Date('2026-03-08T07:00:00Z');
  assert.equal(getZonedDateParts(before, 'America/New_York').minuteKey, '2026-03-08 01:59');
  assert.equal(getZonedDateParts(after, 'America/New_York').minuteKey, '2026-03-08 03:00');
});
