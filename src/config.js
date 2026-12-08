import fs from 'node:fs';
import { parseCronExpression } from './cron.js';

const agyEfforts = new Set(['low', 'medium', 'high', 'xhigh', 'max']);

function isObject(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function isNonEmptyString(value) {
  return typeof value === 'string' && value.trim().length > 0;
}

function checkTimeZone(value) {
  // Newer Intl versions also accept fixed offsets, which aren't IANA zone names.
  if (isNonEmptyString(value) && !/^[+-]/.test(value)) {
    try {
      new Intl.DateTimeFormat('en', { timeZone: value });
      return value;
    } catch (error) {
      if (!(error instanceof RangeError)) throw error;
    }
  }
  throw new Error('timezone must be a valid IANA time zone');
}

function parseJob(job, defaultTimeZone) {
  if (!isObject(job)) throw new Error('must be an object');

  const {
    name, enabled = true, provider, cron, timezone = defaultTimeZone,
    prompt = '仅输出：你好', model, effort, timeoutSeconds = 120, extraArgs = [],
  } = job;

  if (!isNonEmptyString(name)) throw new Error('name must be a non-empty string');
  if (typeof enabled !== 'boolean') throw new Error('enabled must be a boolean');
  if (provider !== 'codex' && provider !== 'agy') throw new Error('provider must be codex or agy');

  const parsedCron = parseCronExpression(cron);
  checkTimeZone(timezone);
  if (!isNonEmptyString(prompt)) throw new Error('prompt must be a non-empty string');
  if (model !== undefined && !isNonEmptyString(model)) throw new Error('model must be a non-empty string');
  if (effort !== undefined) {
    if (!isNonEmptyString(effort)) throw new Error('effort must be a non-empty string');
    if (provider === 'agy' && !agyEfforts.has(effort)) {
      throw new Error(`effort for agy must be one of ${[...agyEfforts].join(', ')}`);
    }
  }
  if (!Number.isSafeInteger(timeoutSeconds) || timeoutSeconds <= 0) {
    throw new Error('timeoutSeconds must be a positive integer');
  }
  if (!Array.isArray(extraArgs) || extraArgs.some(arg => typeof arg !== 'string')) {
    throw new Error('extraArgs must be an array of strings');
  }

  return { name, enabled, provider, cron, parsedCron, timezone, prompt, model, effort, timeoutSeconds, extraArgs };
}

export function loadConfig(configPath, env = process.env) {
  const path = configPath || env.CONFIG_PATH || '/config/config.json';
  let source;
  try {
    source = fs.readFileSync(path, 'utf8');
  } catch (error) {
    throw new Error(`Cannot read config ${path}: ${error.message}`, { cause: error });
  }

  let config;
  try {
    config = JSON.parse(source);
  } catch (error) {
    throw new Error(`Invalid JSON in config ${path}: ${error.message}`, { cause: error });
  }

  if (!isObject(config)) throw new Error('Config must be an object');
  if (!Array.isArray(config.jobs) || config.jobs.length === 0) {
    throw new Error('Config jobs must be a non-empty array');
  }
  const { timezone = env.TZ || 'Asia/Shanghai' } = config;
  checkTimeZone(timezone);

  const names = new Set();
  const jobs = config.jobs.map((job, index) => {
    try {
      const parsed = parseJob(job, timezone);
      if (names.has(parsed.name)) throw new Error(`duplicate job name ${JSON.stringify(parsed.name)}`);
      names.add(parsed.name);
      return parsed;
    } catch (error) {
      throw new Error(`jobs[${index}]: ${error.message}`, { cause: error });
    }
  });

  return { timezone, jobs };
}
