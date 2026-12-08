import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { PassThrough } from 'node:stream';
import test from 'node:test';
import { buildCommand, runJob } from '../src/runner.js';

const baseJob = {
  name: 'morning', provider: 'codex', prompt: '仅输出：你好\n', timeoutSeconds: 1, extraArgs: [],
};
const silent = { log() {} };

function fakeChild() {
  const child = new EventEmitter();
  child.stdin = new PassThrough();
  child.stdout = new PassThrough();
  child.stderr = new PassThrough();
  child.kill = () => true;
  return child;
}

test('builds Codex commands with stdin and optional overrides', () => {
  const args = ['exec', '--skip-git-repo-check', '--ephemeral', '--sandbox', 'read-only', '--color', 'never'];
  assert.deepEqual(buildCommand(baseJob, {}), { command: 'codex', args: [...args, '-'], stdin: baseJob.prompt });
  assert.deepEqual(buildCommand({
    ...baseJob, model: 'example', effort: 'high', extraArgs: ['--flag', 'value'],
  }, { CODEX_BIN: '/other/codex' }), {
    command: '/other/codex',
    args: [...args, '-m', 'example', '-c', 'model_reasoning_effort="high"', '--flag', 'value', '-'],
    stdin: baseJob.prompt,
  });
  assert.equal(buildCommand({ ...baseJob, effort: 'high"\\' }, {}).args.at(-2),
    String.raw`model_reasoning_effort="high\"\\"`);
});

test('builds agy commands with the prompt and timeout as arguments', () => {
  const job = { ...baseJob, provider: 'agy', timeoutSeconds: 42 };
  const args = ['-p', job.prompt, '--disable-slash-commands', '--print-timeout', '42s'];
  assert.deepEqual(buildCommand(job, {}), { command: 'agy', args, stdin: null });
  assert.deepEqual(buildCommand({ ...job, model: 'example', effort: 'low', extraArgs: ['--flag'] }, {
    AGY_BIN: '/other/agy',
  }), {
    command: '/other/agy', args: [...args, '--model', 'example', '--effort', 'low', '--flag'], stdin: null,
  });
});

test('captures subprocess output, closes stdin, and logs the result', async () => {
  const child = fakeChild();
  const logs = [];
  const env = { CODEX_BIN: '/other/codex' };
  let input = '';
  child.stdin.on('data', chunk => { input += chunk; });
  child.stdin.on('end', () => {
    const bytes = Buffer.from('你好');
    child.stdout.write(bytes.subarray(0, 2));
    child.stdout.write(bytes.subarray(2));
    child.stderr.write('a diagnostic');
    child.emit('close', 0);
  });

  let spawnCall;
  const result = await runJob(baseJob, {
    env, logger: { log: line => logs.push(JSON.parse(line)) },
    spawnFn: (...args) => { spawnCall = args; return child; },
  });
  const spec = buildCommand(baseJob, env);
  assert.deepEqual(spawnCall, [spec.command, spec.args, { env, stdio: ['pipe', 'pipe', 'pipe'] }]);
  assert.equal(input, baseJob.prompt);
  assert.deepEqual(result, {
    ok: true, code: 0, timedOut: false, durationMs: result.durationMs, stdout: '你好', stderr: 'a diagnostic',
  });
  assert.ok(result.durationMs >= 0);
  assert.equal(logs.length, 1);
  assert.ok(Number.isFinite(Date.parse(logs[0].timestamp)));
  assert.deepEqual(logs[0], {
    timestamp: logs[0].timestamp, job: 'morning', provider: 'codex', status: 'success', command: spec.command,
    ...result,
  });
});

test('dry-run logs the plan without spawning a subprocess', async context => {
  const spawnFn = context.mock.fn();
  const log = context.mock.fn();
  const result = await runJob(baseJob, { dryRun: true, spawnFn, logger: { log } });
  assert.equal(spawnFn.mock.callCount(), 0);
  assert.equal(JSON.parse(log.mock.calls[0].arguments[0]).status, 'dry-run');
  assert.equal(result.ok, true);
  assert.equal(result.code, null);
});

test('bounds both outputs and reports a nonzero agy exit', async () => {
  const child = fakeChild();
  const spawnFn = (command, args, { stdio }) => {
    assert.equal(command, 'agy');
    assert.deepEqual(stdio, ['ignore', 'pipe', 'pipe']);
    setImmediate(() => {
      child.stdout.write('x'.repeat(6000));
      child.stderr.write('y'.repeat(6000));
      child.emit('close', 17);
    });
    return child;
  };
  const result = await runJob({ ...baseJob, provider: 'agy' }, { spawnFn, logger: silent });
  assert.equal(result.code, 17);
  assert.equal(result.ok, false);
  assert.equal(result.timedOut, false);
  assert.equal(result.stdout, `${'x'.repeat(4096)}\n[truncated]`);
  assert.equal(result.stderr, `${'y'.repeat(4096)}\n[truncated]`);
  assert.equal(child.stdin.writableEnded, false);
});

test('resolves synchronous spawn errors and emitted process errors', async () => {
  const thrown = await runJob(baseJob, {
    logger: { log() { throw new Error('logger failed'); } },
    spawnFn() { throw new Error('spawn failed'); },
  });
  assert.equal(thrown.ok, false);
  assert.equal(thrown.code, null);
  assert.match(thrown.stderr, /spawn failed/);

  const child = fakeChild();
  const pending = runJob(baseJob, { spawnFn: () => child, logger: silent });
  child.stdin.emit('error', new Error('EPIPE'));
  child.emit('error', new Error('ENOENT'));
  child.emit('close', -2);
  const result = await pending;
  assert.equal(result.ok, false);
  assert.equal(result.timedOut, false);
  assert.match(result.stderr, /EPIPE\nENOENT/);
});

test('a timed-out run sends TERM, skips KILL if it exits, and reports timeout even on exit 0', async () => {
  const child = fakeChild();
  const signals = [];
  child.kill = signal => {
    signals.push(signal);
    child.emit('exit', 0);
    child.emit('close', 0);
    return true;
  };
  const result = await runJob(baseJob, { spawnFn: () => child, logger: silent });
  assert.deepEqual(signals, ['SIGTERM']);
  assert.equal(result.timedOut, true);
  assert.equal(result.ok, false);
  assert.equal(result.code, 0);
});

test('escalates to KILL when the process ignores TERM', async () => {
  const child = fakeChild();
  const signals = [];
  child.kill = signal => {
    signals.push(signal);
    if (signal === 'SIGKILL') child.emit('close', null);
    return true;
  };
  const result = await runJob(baseJob, { spawnFn: () => child, logger: silent });
  assert.deepEqual(signals, ['SIGTERM', 'SIGKILL']);
  assert.equal(result.timedOut, true);
  assert.equal(result.ok, false);
});

test('aborts an active run without reporting a timeout', async () => {
  const controller = new AbortController();
  const child = fakeChild();
  const signals = [];
  child.kill = signal => {
    signals.push(signal);
    child.emit('close', null);
    return true;
  };
  const pending = runJob(baseJob, { spawnFn: () => child, logger: silent, signal: controller.signal });
  controller.abort();
  const result = await pending;
  assert.deepEqual(signals, ['SIGTERM']);
  assert.equal(result.timedOut, false);
  assert.equal(result.ok, false);
});
