import 'fake-indexeddb/auto';
import test, {after} from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {writeFile, rm} from 'node:fs/promises';

const bundle = await build({stdin: {contents: "export * from './src/api/musicProvider';export * from './src/api/directApi'", resolveDir: process.cwd()}, bundle: true, platform: 'node', format: 'esm', write: false});
const bundleFile = new URL('../../.local/test-direct-command-race.mjs', import.meta.url);
await writeFile(bundleFile, bundle.outputFiles[0].text);
after(() => rm(bundleFile, {force: true}));
const {SubsonicProvider, createDirectApi} = await import(bundleFile.href);
globalThis.window = new EventTarget();

function fixture() {
  const provider = new SubsonicProvider(crypto.randomUUID(), async() => ({data: {}, total: null}));
  let release, entered;
  const loaded = new Promise(resolve => {release = resolve;});
  const loading = new Promise(resolve => {entered = resolve;});
  provider.tracks = async() => {entered(); return loaded;};
  const api = createDirectApi(provider);
  return {api, loading, release: () => release({total: 1, items: [{id: 'new', library_id: 'remote', available: true, metadata: {title: 'New'}}]})};
}

test('a delayed queue replacement cannot undo a newer pause command', async() => {
  const {api, loading, release} = fixture();
  const initial = await api('/playback/current');
  const replacing = api(`/playback/sessions/${initial.id}/commands`, 'POST', {command_id: 'replace', expected_version: initial.version, action: 'replace', source: {asset_ids: ['new']}});
  const rejected = assert.rejects(replacing, error => error.status === 409);
  await loading;
  const paused = await api(`/playback/sessions/${initial.id}/commands`, 'POST', {command_id: 'pause', expected_version: initial.version, action: 'pause'});
  release();
  await rejected;
  const current = await api('/playback/current');
  assert.equal(current.version, paused.session.version);
  assert.equal(current.desired_state, 'paused');
  assert.equal(current.queue_count, 0);
});

test('an aborted source lookup never changes the queue when its result arrives', async() => {
  const {api, loading, release} = fixture();
  const initial = await api('/playback/current'), controller = new AbortController();
  const replacing = api(`/playback/sessions/${initial.id}/commands`, 'POST', {command_id: 'replace', expected_version: initial.version, action: 'replace', source: {asset_ids: ['new']}}, {signal: controller.signal});
  const rejected = assert.rejects(replacing, {name: 'AbortError'});
  await loading;
  controller.abort(); release();
  await rejected;
  const current = await api('/playback/current');
  assert.equal(current.version, initial.version);
  assert.equal(current.queue_count, 0);
});

test('concurrent retries of one command add its songs only once', async() => {
  const {api, loading, release} = fixture();
  const initial = await api('/playback/current');
  const body = {command_id: 'same', expected_version: initial.version, action: 'append', source: {asset_ids: ['new']}};
  const first = api(`/playback/sessions/${initial.id}/commands`, 'POST', body);
  await loading;
  const second = api(`/playback/sessions/${initial.id}/commands`, 'POST', body);
  await new Promise(resolve => setImmediate(resolve));
  release();
  const results = await Promise.all([first, second]);
  assert.equal(results.filter(result => result.duplicate).length, 1);
  assert.equal((await api('/playback/current')).queue_count, 1);
});
