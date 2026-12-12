import assert from 'node:assert/strict';
import test from 'node:test';
import {build} from 'esbuild';

const bundle = await build({
  entryPoints: ['./src/libraryScanMonitor.ts'], bundle: true, write: false, platform: 'node', format: 'esm',
});
const {startLibraryScanMonitor} = await import('data:text/javascript;base64,' +
  Buffer.from(bundle.outputFiles[0].contents).toString('base64'));
const turn = () => new Promise(resolve => setImmediate(resolve));
const job = (id, status) => ({id, status, library_id: 'fixture', progress: {}, error: null});

function setup(t, read, refresh = async () => {}, readSettings = async () => ({})) {
  t.mock.timers.enable({apis: ['setTimeout']});
  const published = [], errors = [], requests = [], refreshes = [];
  const api = async (path, method, body, {signal}) => {
    if (path === '/scan-settings') return readSettings();
    assert.equal(path, '/scans');
    requests.push(signal);
    return read(signal);
  };
  const monitor = startLibraryScanMonitor(api, jobs => published.push(jobs), async signal => {
    refreshes.push(signal);
    await refresh();
  }, error => errors.push(error.message));
  t.after(() => monitor.stop());
  return {...monitor, published, errors, requests, refreshes, async advance(ms) {
    t.mock.timers.tick(ms);
    await turn();
  }};
}

test('reconciles a startup snapshot and scans that finish between idle polls only once', async t => {
  let jobs = [job('old', 'complete')];
  const x = setup(t, () => jobs);
  await turn();
  assert.equal(x.refreshes.length, 1);
  await x.advance(60000);
  assert.equal(x.refreshes.length, 1);
  jobs = [job('scheduled', 'complete'), ...jobs];
  await x.advance(60000);
  assert.equal(x.refreshes.length, 2);
  await x.advance(60000);
  assert.equal(x.refreshes.length, 2);
});

test('an observed scan completion retries a failed catalog refresh', async t => {
  let jobs = [job('recover', 'running')], attempts = 0;
  const x = setup(t, () => jobs, async () => {
    if (++attempts === 1) throw Error('temporary catalog failure');
  });
  await turn();
  assert.equal(x.refreshes.length, 0);
  jobs = [job('recover', 'failed')];
  await x.advance(5000);
  assert.deepEqual(x.errors, ['temporary catalog failure']);
  assert.equal(x.refreshes.length, 1);
  await x.advance(5000);
  assert.equal(x.refreshes.length, 2);
  await x.advance(60000);
  assert.equal(x.refreshes.length, 2);
});

test('submissions coalesce while a read is in flight and suppress its stale snapshot', async t => {
  let finish;
  const stale = new Promise(resolve => { finish = resolve; });
  const running = [job('new', 'running')];
  let reads = 0;
  const x = setup(t, () => ++reads === 1 ? stale : running);
  x.kick();
  x.kick();
  await x.advance(100);
  assert.equal(reads, 1);
  finish([]);
  await turn();
  assert.deepEqual(x.published, []);
  await x.advance(100);
  assert.deepEqual(x.published, [running]);
  assert.equal(reads, 2);
  await x.advance(5000);
  assert.equal(reads, 3);
});

test('stopping the monitor cancels the old connection and ignores late results', async t => {
  let finish;
  const x = setup(t, () => new Promise(resolve => { finish = resolve; }));
  x.stop();
  assert.equal(x.requests[0].aborted, true);
  finish([job('old', 'complete')]);
  await x.advance(60000);
  assert.deepEqual(x.published, []);
  assert.equal(x.refreshes.length, 0);
  assert.equal(x.requests.length, 1);
});

test('a failed settings read still reconciles completed jobs without starting a second poll', async t => {
  let finish;
  const delayed = new Promise(resolve => { finish = resolve; });
  const completed = [job('scheduled', 'complete')];
  const x = setup(t, () => delayed, undefined, async () => { throw Error('settings unavailable'); });
  await x.advance(60000);
  assert.equal(x.requests.length, 1);
  finish(completed);
  await turn();
  assert.deepEqual(x.published, [completed]);
  assert.equal(x.refreshes.length, 1);
  assert.deepEqual(x.errors, ['settings unavailable']);
});
