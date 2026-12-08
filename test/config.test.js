import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { loadConfig } from '../src/config.js';
import { matchesCron } from '../src/cron.js';

const job = { name: 'morning', provider: 'codex', cron: '30 6 * * 1-5' };

function source(context, config) {
  return context.mock.method(fs, 'readFileSync', () => JSON.stringify(config));
}

test('loads the example config from disk', () => {
  const config = loadConfig(new URL('../config.example.json', import.meta.url), {});
  assert.equal(config.timezone, 'Asia/Shanghai');
  assert.deepEqual(config.jobs.map(job => [job.name, job.provider, job.enabled, job.effort]), [
    ['codex-morning', 'codex', true, undefined], ['agy-morning', 'agy', true, 'low'],
  ]);
});

test('honors config path precedence and all job defaults', context => {
  const read = source(context, { jobs: [job] });
  const env = { CONFIG_PATH: '/env/config.json', TZ: 'UTC' };
  const config = loadConfig('/explicit/config.json', env);
  loadConfig(undefined, env);
  assert.equal(loadConfig('', {}).timezone, 'Asia/Shanghai');
  assert.deepEqual(read.mock.calls.map(call => call.arguments), [
    ['/explicit/config.json', 'utf8'], ['/env/config.json', 'utf8'], ['/config/config.json', 'utf8'],
  ]);
  assert.equal(config.timezone, 'UTC');
  const { parsedCron, ...loadedJob } = config.jobs[0];
  assert.deepEqual(loadedJob, {
    ...job, enabled: true, timezone: 'UTC', prompt: '仅输出：你好', timeoutSeconds: 120,
    extraArgs: [], model: undefined, effort: undefined,
  });
  assert.equal(matchesCron(parsedCron, { minute: 30, hour: 6, day: 7, month: 12, dayOfWeek: 1 }), true);
});

test('preserves explicit overrides and accepts each agy effort', context => {
  const efforts = ['low', 'medium', 'high', 'xhigh', 'max'];
  const agyJobs = efforts.map(effort => ({ ...job, name: effort, provider: 'agy', effort }));
  const override = {
    ...job, enabled: false, timezone: 'Pacific/Auckland', prompt: '  custom prompt  ',
    model: 'custom', effort: 'custom effort', timeoutSeconds: 9, extraArgs: ['--flag', 'value'],
  };
  source(context, { timezone: 'Europe/Paris', jobs: [override, ...agyJobs] });
  const config = loadConfig('/example.json', { TZ: 'UTC' });
  assert.equal(config.timezone, 'Europe/Paris');
  const { parsedCron, ...loadedJob } = config.jobs[0];
  assert.deepEqual(loadedJob, override);
  assert.deepEqual(config.jobs.slice(1).map(job => [job.timezone, job.effort]),
    efforts.map(effort => ['Europe/Paris', effort]));
});

test('reports read and JSON parse failures with the config path', context => {
  const read = context.mock.method(fs, 'readFileSync', () => { throw new Error('missing'); });
  assert.throws(() => loadConfig('/missing.json', {}), /Cannot read config \/missing.json.*missing/);
  read.mock.mockImplementation(() => '{broken');
  assert.throws(() => loadConfig('/invalid.json', {}), /Invalid JSON in config \/invalid.json/);
});

test('rejects invalid top-level config and invalid fallback time zones', context => {
  const read = source(context, null);
  for (const [config, error] of [
    [null, /Config must be an object/], [[], /Config must be an object/],
    [{}, /jobs must be a non-empty array/], [{ jobs: [] }, /jobs must be a non-empty array/],
    [{ jobs: {} }, /jobs must be a non-empty array/],
    [{ timezone: null, jobs: [job] }, /timezone.*IANA/],
    [{ timezone: '+08:00', jobs: [job] }, /timezone.*IANA/],
  ]) {
    read.mock.mockImplementation(() => JSON.stringify(config));
    assert.throws(() => loadConfig('/example.json', {}), error);
  }
  read.mock.mockImplementation(() => JSON.stringify({ jobs: [job] }));
  assert.throws(() => loadConfig('/example.json', { TZ: 'Mars/Olympus' }), /timezone.*IANA/);
});

test('reports invalid fields with the job index and rejects duplicate names', context => {
  const read = source(context, {});
  for (const [badJob, error] of [
    [null, /jobs\[0\].*object/], [{ ...job, name: ' ' }, /jobs\[0\].*name/],
    [{ ...job, enabled: 'false' }, /jobs\[0\].*enabled/],
    [{ ...job, provider: 'other' }, /jobs\[0\].*provider/],
    [{ ...job, cron: undefined }, /jobs\[0\].*Cron expression/],
    [{ ...job, cron: '99 * * * *' }, /jobs\[0\].*minute/],
    [{ ...job, timezone: 'Not/A_Zone' }, /jobs\[0\].*timezone/],
    [{ ...job, prompt: '' }, /jobs\[0\].*prompt/], [{ ...job, model: 1 }, /jobs\[0\].*model/],
    [{ ...job, effort: '' }, /jobs\[0\].*effort/],
    [{ ...job, provider: 'agy', effort: 'custom' }, /jobs\[0\].*effort for agy/],
    [{ ...job, timeoutSeconds: 0 }, /jobs\[0\].*timeoutSeconds/],
    [{ ...job, timeoutSeconds: 2.5 }, /jobs\[0\].*timeoutSeconds/],
    [{ ...job, extraArgs: '--flag' }, /jobs\[0\].*extraArgs/],
    [{ ...job, extraArgs: ['--flag', null] }, /jobs\[0\].*extraArgs/],
  ]) {
    read.mock.mockImplementation(() => JSON.stringify({ jobs: [badJob] }));
    assert.throws(() => loadConfig('/example.json', {}), error);
  }
  read.mock.mockImplementation(() => JSON.stringify({ jobs: [job, { ...job, enabled: false }] }));
  assert.throws(() => loadConfig('/example.json', {}), /jobs\[1\].*duplicate job name.*morning/);
});
