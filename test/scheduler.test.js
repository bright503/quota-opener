import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { parseCronExpression } from '../src/cron.js';
import { createScheduler } from '../src/scheduler.js';

function job(name, cron = '* * * * *', timezone = 'UTC', enabled = true) {
  return { name, cron, timezone, enabled, parsedCron: parseCronExpression(cron) };
}

test('matches each enabled job in its own time zone', async context => {
  const runJobFn = context.mock.fn();
  const jobs = [
    job('shanghai', '30 6 * * 1-5', 'Asia/Shanghai'),
    job('utc', '30 6 * * 1-5'),
    job('disabled', '30 22 * * 0', 'UTC', false),
  ];
  const scheduler = createScheduler({ jobs }, { runJobFn });
  await scheduler.tick(new Date('2026-12-06T22:29:59Z'));
  assert.equal(runJobFn.mock.callCount(), 0);
  await scheduler.tick(new Date('2026-12-06T22:30:00Z'));
  await scheduler.tick(new Date('2026-12-06T22:30:59Z'));
  await scheduler.tick(new Date('2026-12-07T06:30:00Z'));
  assert.deepEqual(runJobFn.mock.calls.map(call => call.arguments[0].name), ['shanghai', 'utc']);
});

test('deduplicates repeated local minutes when daylight saving time ends', async context => {
  const runJobFn = context.mock.fn();
  const jobs = [job('fall-back', '30,31 1 * * *', 'America/New_York')];
  const scheduler = createScheduler({ jobs }, { runJobFn });
  for (const time of ['05:30', '05:31', '06:30', '06:31']) {
    await scheduler.tick(new Date(`2026-11-01T${time}:00Z`));
  }
  assert.equal(runJobFn.mock.callCount(), 2);
  await scheduler.tick(new Date('2026-11-02T06:30:00Z'));
  assert.equal(runJobFn.mock.callCount(), 3);
});

test('skips overlap once per minute while other jobs can run', async context => {
  let release;
  const pendingRun = new Promise(resolve => { release = resolve; });
  const runJobFn = context.mock.fn(currentJob => currentJob.name === 'slow' ? pendingRun : undefined);
  const logger = { warn: context.mock.fn(), error: context.mock.fn() };
  const jobs = [job('slow'), job('fast', '31-32 * * * *')];
  const scheduler = createScheduler({ jobs }, { runJobFn, logger });

  const firstTick = scheduler.tick(new Date('2026-12-07T06:30:00Z'));
  await scheduler.tick(new Date('2026-12-07T06:31:00Z'));
  await scheduler.tick(new Date('2026-12-07T06:31:01Z'));
  assert.equal(logger.warn.mock.callCount(), 1);
  assert.match(logger.warn.mock.calls[0].arguments[0], /slow.*previous run is still active/);
  assert.deepEqual(runJobFn.mock.calls.map(call => call.arguments[0].name), ['slow', 'fast']);

  release();
  await firstTick;
  await scheduler.tick(new Date('2026-12-07T06:31:59Z'));
  assert.equal(runJobFn.mock.callCount(), 2);
  await scheduler.tick(new Date('2026-12-07T06:32:00Z'));
  assert.deepEqual(runJobFn.mock.calls.map(call => call.arguments[0].name), ['slow', 'fast', 'slow', 'fast']);
});

test('clears the running state after an injected runner fails', async context => {
  const logger = { warn: context.mock.fn(), error: context.mock.fn() };
  const runJobFn = context.mock.fn(() => { throw new Error('injected failure'); });
  const scheduler = createScheduler({ jobs: [job('retry')] }, { runJobFn, logger });
  await scheduler.tick(new Date('2026-12-07T06:30:00Z'));
  runJobFn.mock.mockImplementation(() => Promise.reject(new Error('rejected run')));
  await scheduler.tick(new Date('2026-12-07T06:31:00Z'));
  assert.equal(runJobFn.mock.callCount(), 2);
  assert.equal(logger.warn.mock.callCount(), 0);
  assert.match(logger.error.mock.calls[0].arguments[0], /retry.*injected failure/);
  assert.match(logger.error.mock.calls[1].arguments[0], /retry.*rejected run/);
});

test('start polls once immediately, then on interval, and stop drains runs', { timeout: 2000 }, async context => {
  const options = { dryRun: true, env: {}, signal: new AbortController().signal };
  let minute = 0;
  const nowFn = context.mock.fn(() => new Date(Date.UTC(2026, 11, 7, 6, minute++)));
  let secondRun;
  const secondRunStarted = new Promise(resolve => { secondRun = resolve; });
  let release;
  const pendingRun = new Promise(resolve => { release = resolve; });
  const runJobFn = context.mock.fn(() => {
    if (nowFn.mock.callCount() === 2) {
      secondRun();
      return pendingRun;
    }
  });
  const scheduler = createScheduler({ jobs: [job('poll')] }, { ...options, tickMs: 10, nowFn, runJobFn });
  context.after(() => { release(); return scheduler.stop(); });
  scheduler.start();
  scheduler.start();
  assert.equal(nowFn.mock.callCount(), 1);
  await secondRunStarted;

  let drained = false;
  const stopping = scheduler.stop().then(() => { drained = true; });
  await new Promise(resolve => setTimeout(resolve, 25));
  assert.equal(drained, false);
  assert.equal(nowFn.mock.callCount(), 2);
  release();
  await stopping;
  assert.deepEqual(runJobFn.mock.calls[0].arguments[1], { logger: console, ...options });
});

for (const stopSignal of ['SIGINT', 'SIGTERM']) {
  test(`CLI scheduler exits cleanly on ${stopSignal} after printing its summary`, {
    skip: process.platform === 'win32', timeout: 5000,
  }, async context => {
    const cli = fileURLToPath(new URL('../src/cli.js', import.meta.url));
    const config = fileURLToPath(new URL('../config.example.json', import.meta.url));
    const child = spawn(process.execPath, [cli, '--config', config, '--dry-run'], {
      stdio: ['ignore', 'pipe', 'inherit'],
    });
    context.after(() => { child.kill('SIGKILL'); });
    let output = '';
    let signalled = false;
    child.stdout.setEncoding('utf8').on('data', chunk => {
      output += chunk;
      if (!signalled && output.includes('agy-morning')) signalled = child.kill(stopSignal);
    });

    const [code, signal] = await once(child, 'close');
    assert.equal(code, 0, output);
    assert.equal(signal, null);
    assert.ok(output.includes(`Received ${stopSignal}. Stopping the scheduler.`));
  });
}
