import { spawn } from 'node:child_process';

const outputLimit = 4096;
const killGraceMs = 1000;
const maxTimerDelay = 2 ** 31 - 1;

export function buildCommand(job, env = process.env) {
  const extraArgs = job.extraArgs ?? [];
  if (job.provider === 'codex') {
    const args = ['exec', '--skip-git-repo-check', '--ephemeral', '--sandbox', 'read-only', '--color', 'never'];
    if (job.model) args.push('-m', job.model);
    if (job.effort) args.push('-c', `model_reasoning_effort=${JSON.stringify(job.effort)}`);
    args.push(...extraArgs, '-');
    return { command: env.CODEX_BIN || 'codex', args, stdin: job.prompt };
  }

  if (job.provider === 'agy') {
    const args = ['-p', job.prompt, '--disable-slash-commands', '--print-timeout', `${job.timeoutSeconds}s`];
    if (job.model) args.push('--model', job.model);
    if (job.effort) args.push('--effort', job.effort);
    args.push(...extraArgs);
    return { command: env.AGY_BIN || 'agy', args, stdin: null };
  }

  throw new Error(`Unsupported provider ${job.provider}`);
}

function captureOutput() {
  let output = '';
  let truncated = false;
  return {
    append(chunk) {
      const text = String(chunk);
      const remaining = outputLimit - output.length;
      if (text.length > remaining) truncated = true;
      output += text.slice(0, remaining);
    },
    read() {
      return truncated ? `${output}\n[truncated]` : output;
    },
  };
}

export function runJob(job, options = {}) {
  const { dryRun = false, spawnFn = spawn, env = process.env, logger = console, signal } = options;
  const startedAt = performance.now();

  return new Promise(resolve => {
    const stdout = captureOutput();
    const stderr = captureOutput();
    let child;
    let command;
    let timeoutTimer;
    let killTimer;
    let timedOut = false;
    let stopping = false;
    let exited = false;
    let settled = false;

    function finish(code = null, status = 'failed') {
      if (settled) return;
      settled = true;
      clearTimeout(timeoutTimer);
      clearTimeout(killTimer);
      signal?.removeEventListener('abort', abort);
      const result = {
        ok: status === 'success' || status === 'dry-run',
        code,
        timedOut,
        durationMs: Math.round(performance.now() - startedAt),
        stdout: stdout.read(),
        stderr: stderr.read(),
      };
      resolve(result);
      try {
        logger.log(JSON.stringify({
          timestamp: new Date().toISOString(), job: job.name, provider: job.provider,
          status, command, ...result,
        }));
      } catch {
        // A logging failure must not affect the job result.
      }
    }

    function sendSignal(name) {
      try {
        child.kill(name);
      } catch (error) {
        stderr.append(`\n${error.message}`);
      }
    }

    function requestStop() {
      if (settled || stopping) return;
      stopping = true;
      clearTimeout(timeoutTimer);
      killTimer = setTimeout(() => {
        if (!exited) sendSignal('SIGKILL');
        // A descendant may still hold the pipes open after the CLI exits.
        child.stdin?.destroy?.();
        child.stdout?.destroy?.();
        child.stderr?.destroy?.();
        finish(child.exitCode ?? null, timedOut ? 'timeout' : 'aborted');
      }, killGraceMs);
      if (!exited) sendSignal('SIGTERM');
    }

    function abort() {
      requestStop();
    }

    function scheduleTimeout(deadline) {
      const remaining = deadline - performance.now();
      if (remaining <= 0) {
        timedOut = true;
        requestStop();
      } else {
        timeoutTimer = setTimeout(scheduleTimeout, Math.min(Math.ceil(remaining), maxTimerDelay), deadline);
      }
    }

    try {
      const spec = buildCommand(job, env);
      command = spec.command;
      if (dryRun) return finish(null, 'dry-run');
      if (signal?.aborted) return finish(null, 'aborted');
      const timeoutMs = job.timeoutSeconds * 1000;
      if (!Number.isFinite(timeoutMs) || timeoutMs <= 0) throw new Error('Invalid job timeout');

      child = spawnFn(command, spec.args, { env, stdio: [spec.stdin === null ? 'ignore' : 'pipe', 'pipe', 'pipe'] });
      child.on('error', error => {
        stderr.append(`\n${error.message}`);
        if (!stopping) finish();
      });
      child.once('exit', () => { exited = true; });
      child.once('close', code => {
        const status = timedOut ? 'timeout' : stopping ? 'aborted' : code === 0 ? 'success' : 'failed';
        finish(code, status);
      });

      for (const [stream, output] of [[child.stdout, stdout], [child.stderr, stderr]]) {
        stream?.setEncoding?.('utf8');
        stream?.on('data', chunk => output.append(chunk));
        stream?.on('error', error => stderr.append(`\n${error.message}`));
      }
      child.stdin?.on?.('error', error => stderr.append(`\n${error.message}`));
      if (spec.stdin !== null) {
        child.stdin.write(spec.stdin);
        child.stdin.end();
      }

      if (settled) return;
      signal?.addEventListener('abort', abort, { once: true });
      if (signal?.aborted) abort();
      if (!settled && !stopping) scheduleTimeout(startedAt + timeoutMs);
    } catch (error) {
      stderr.append(error.message);
      finish();
    }
  });
}
