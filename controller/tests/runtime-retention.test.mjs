import 'fake-indexeddb/auto';
import test, {after} from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {writeFile, rm} from 'node:fs/promises';

const bundle = await build({stdin: {contents: "export * from './src/playback/presentation';export * from './src/playback/localQueue';export * from './src/api/musicProvider';export * from './src/api/directApi'", resolveDir: process.cwd()}, bundle: true, platform: 'node', format: 'esm', write: false});
const bundleFile = new URL('../../.local/test-controller-runtime-retention.mjs', import.meta.url);
await writeFile(bundleFile, bundle.outputFiles[0].text);
after(() => rm(bundleFile, {force: true}));
const {presentationChanged, LocalQueue, SubsonicProvider, createDirectApi} = await import(bundleFile.href);
globalThis.window = new EventTarget();

test('unchanged local playback reports do not serialize shared metadata, quality or AutoDJ', () => {
  const queue = new LocalQueue('presentation-runtime');
  queue.command('replace', {}, [{id: 'track', library_id: 'library', available: true,
    metadata: {title: 'Title', artist: ['Artist'], cover_id: 'cover', rating: 3.5, nested: {notes: 'long'.repeat(1000)}}}]);
  const quality = {version: 1, preferences: {mode: 'original'}, stream: {limit_kbps: null}};
  const autoDJ = {enabled: false, message: 'No continuation'};
  queue.state.output.quality = quality;
  queue.state.auto_dj = autoDJ;
  queue.report({state: 'playing', position: 1});
  const metadata = queue.state.current.track.metadata;
  const original = JSON.stringify;
  let serialized = 0;
  JSON.stringify = function(value, ...args) {
    if (value === metadata || value === quality || value === autoDJ) serialized++;
    return original.call(this, value, ...args);
  };
  try {
    for (let n = 0; n < 1000; n++) {
      const previous = queue.state;
      const next = queue.report({state: 'playing', position: n + 2, sequence: n + 1});
      assert.equal(presentationChanged(previous, next), false);
      assert.equal(next.queue, previous.queue);
    }
  } finally {JSON.stringify = original;}
  assert.equal(serialized, 0);
});

test('newly decoded snapshots retain metadata, quality and AutoDJ change detection', () => {
  const queue = new LocalQueue('decoded-runtime');
  queue.command('replace', {}, [{id: 'track', library_id: 'library', available: true,
    metadata: {title: 'Title', artist: ['Artist'], favorite: true, rating: 3.5, cover_id: 'cover'}}]);
  queue.state.output.quality = {version: 1, stream: {limit_kbps: 192}};
  queue.state.auto_dj = {enabled: true, recipe_id: 'recipe', message: 'Waiting'};
  const state = queue.state;
  const next = () => ({...structuredClone(state), queue: state.queue});
  assert.equal(presentationChanged(state, next()), false);
  for (const change of [
    value => {value.current.track.metadata.rating = 4.5;},
    value => {value.current.track.metadata.favorite = false;},
    value => {value.current.track.metadata.cover_id = 'different';},
    value => {value.current.track.metadata.artist.push('Guest');},
    value => {value.output.quality.stream.limit_kbps = 256;},
    value => {value.auto_dj.message = 'Filled';},
  ]) {const value = next(); change(value); assert.equal(presentationChanged(state, value), true);}
  assert.equal(presentationChanged(state, {...state, queue: [...state.queue]}), true);
});

function setup() {
  const provider = new SubsonicProvider(crypto.randomUUID(), async(endpoint, params = {}) => ({
    data: endpoint === 'getSong' ? {song: {id: params.id, title: params.id, suffix: 'flac'}} : {}, total: null,
  }));
  const api = createDirectApi(provider);
  const reads = new Map();
  const get = provider.store.get.bind(provider.store);
  provider.store.get = async function(key) {
    if (key.startsWith('preferences:')) reads.set(key.slice(12), (reads.get(key.slice(12)) || 0) + 1);
    return get(key);
  };
  return {provider, api, reads};
}

test('read-only preference cache keeps 512 recent values and reloads evicted durable values', async() => {
  const {provider, api, reads} = setup();
  await provider.store.set('preferences:1', {version: 7, favorite: true, rating: 4.5, overrides: {custom: ['preserved']}});
  for (let n = 0; n < 512; n++) await api(`/assets/${n}/preferences`);
  await api('/assets/0/preferences'); // A read makes this the most recent entry.
  await api('/assets/512/preferences');
  await api('/assets/0/preferences');
  const value = await api('/assets/1/preferences');
  assert.equal(reads.get('0'), 1);
  assert.equal(reads.get('1'), 2);
  assert.deepEqual(value, {version: 7, favorite: true, rating: 4.5, overrides: {custom: ['preserved']}});
  await assert.rejects(() => api('/assets/1/preferences', 'PATCH', {expected_version: 1, rating: 1}), error => error.status === 409);
});

test('an old preference edit returns its saved value after more than 512 reads and survives restart', async() => {
  const {provider, api} = setup();
  for (let n = 0; n < 513; n++) await api(`/assets/${n}/preferences`);
  const value = await api('/assets/0/preferences', 'PATCH', {expected_version: 1, rating: 3.5, favorite: true});
  assert.ok(value, 'the saved value must be returned even when a cache entry was evicted');
  assert.equal(value.version, 2);
  assert.equal(value.rating, 3.5);
  assert.equal(value.favorite, true);
  const restarted = createDirectApi(new SubsonicProvider(provider.id, provider.request));
  assert.equal((await restarted('/assets/0/preferences')).rating, 3.5);
  assert.equal((await restarted('/assets/0/preferences')).favorite, true);
  const other = createDirectApi(new SubsonicProvider(crypto.randomUUID(), provider.request));
  assert.equal((await other('/assets/0/preferences')).rating, 0);
});
