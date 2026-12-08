import { getZonedDateParts, matchesCron } from './cron.js';
import { runJob } from './runner.js';

export function createScheduler(config, options = {}) {
  const {
    tickMs = 1000, nowFn = () => new Date(), runJobFn = runJob,
    logger = console, dryRun = false, env = process.env, signal,
  } = options;
  const runningJobs = new Set();
  const activeRuns = new Set();
  const seenByJob = new Map();
  let timer;

  function tick(date = nowFn()) {
    const partsByTimeZone = new Map();
    const runs = [];

    for (const job of config.jobs) {
      if (!job.enabled) continue;
      if (!partsByTimeZone.has(job.timezone)) {
        partsByTimeZone.set(job.timezone, getZonedDateParts(date, job.timezone));
      }
      const parts = partsByTimeZone.get(job.timezone);
      if (!matchesCron(job.parsedCron, parts)) continue;

      const { minuteKey } = parts;
      const dayKey = minuteKey.split(' ')[0];
      if (!seenByJob.has(job.name)) seenByJob.set(job.name, new Map());
      const days = seenByJob.get(job.name);
      if (!days.has(dayKey)) {
        days.set(dayKey, new Set());
        // Keep the previous date as well for clock changes around midnight.
        if (days.size > 2) days.delete(days.keys().next().value);
      }
      const minutes = days.get(dayKey);
      if (minutes.has(minuteKey)) continue;
      minutes.add(minuteKey);

      if (runningJobs.has(job.name)) {
        logger.warn(`${new Date().toISOString()} Skipping ${JSON.stringify(job.name)} at ${minuteKey}: previous run is still active`);
        continue;
      }

      runningJobs.add(job.name);
      const run = Promise.resolve()
        .then(() => runJobFn(job, { dryRun, logger, env, signal }))
        .catch(error => logger.error(`${new Date().toISOString()} ${JSON.stringify(job.name)}: ${error.message}`))
        .finally(() => {
          runningJobs.delete(job.name);
          activeRuns.delete(run);
        });
      activeRuns.add(run);
      runs.push(run);
    }

    return Promise.all(runs);
  }

  async function poll() {
    try {
      await tick();
    } catch (error) {
      logger.error(`${new Date().toISOString()} Scheduler tick failed: ${error.message}`);
    }
  }

  return {
    start() {
      if (timer !== undefined) return;
      timer = setInterval(poll, tickMs);
      void poll();
    },
    stop() {
      clearInterval(timer);
      timer = undefined;
      return Promise.allSettled(activeRuns);
    },
    tick,
  };
}
