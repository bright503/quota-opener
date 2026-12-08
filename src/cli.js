#!/usr/bin/env node
import { setMaxListeners } from 'node:events';
import { parseArgs } from 'node:util';
import { loadConfig } from './config.js';
import { runJob } from './runner.js';
import { createScheduler } from './scheduler.js';

const help = `Usage: quota-opener [options]

  -c, --config <path>   Load this JSON file (default: CONFIG_PATH or /config/config.json)
  --validate-config    Validate the configuration and print a summary
  --dry-run            Log matching jobs without launching either provider
  --run-now            Run all enabled jobs in configuration order
  --run-job <name>     Run a named job, even if disabled
  -h, --help           Show this help

Without an execution option, start the scheduler.`;

function printSummary(config) {
  console.log(`Timezone: ${config.timezone}`);
  for (const job of config.jobs) {
    const state = job.enabled ? 'enabled' : 'disabled';
    console.log(`  ${JSON.stringify(job.name)} [${job.provider}, ${state}] ${job.cron} (${job.timezone})`);
  }
}

async function main() {
  const { values } = parseArgs({
    options: {
      config: { type: 'string', short: 'c' },
      'validate-config': { type: 'boolean' },
      'dry-run': { type: 'boolean' },
      'run-now': { type: 'boolean' },
      'run-job': { type: 'string' },
      help: { type: 'boolean', short: 'h' },
    },
  });
  if (values.help) {
    console.log(help);
    return 0;
  }

  const { config: path, 'run-job': jobName, 'run-now': runNow, 'validate-config': validate } = values;
  const modeCount = [validate, runNow, jobName !== undefined].filter(Boolean).length;
  if (modeCount > 1) throw new Error('Choose only one of --validate-config, --run-now, or --run-job');

  const config = loadConfig(path);
  if (validate) {
    console.log('Configuration is valid.');
    printSummary(config);
    return 0;
  }

  const options = { dryRun: values['dry-run'] };
  if (runNow || jobName !== undefined) {
    const jobs = jobName === undefined
      ? config.jobs.filter(job => job.enabled)
      : config.jobs.filter(job => job.name === jobName);
    if (jobName !== undefined && jobs.length === 0) throw new Error(`Unknown job ${JSON.stringify(jobName)}`);

    let ok = true;
    for (const job of jobs) {
      const result = await runJob(job, options);
      if (!result.ok) ok = false;
    }
    return ok ? 0 : 1;
  }

  const controller = new AbortController();
  setMaxListeners(Math.max(10, config.jobs.length), controller.signal);
  const scheduler = createScheduler(config, { ...options, signal: controller.signal });
  await new Promise(resolve => {
    let stopping = false;
    async function shutdown(signal) {
      if (stopping) return;
      stopping = true;
      console.log(`Received ${signal}. Stopping the scheduler.`);
      const drained = scheduler.stop();
      controller.abort();
      await drained;
      process.off('SIGINT', onInterrupt);
      process.off('SIGTERM', onTerminate);
      resolve();
    }

    const onInterrupt = () => { void shutdown('SIGINT'); };
    const onTerminate = () => { void shutdown('SIGTERM'); };
    process.on('SIGINT', onInterrupt);
    process.on('SIGTERM', onTerminate);
    printSummary(config);
    scheduler.start();
  });
  return 0;
}

try {
  process.exitCode = await main();
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
