import test from 'node:test';
import assert from 'node:assert/strict';
import { build } from 'esbuild';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, dirname, basename, resolve } from 'node:path';
import { pathToFileURL, fileURLToPath } from 'node:url';

// Render the real queue component, not a second implementation of its slicing.
const temp = await mkdtemp(join(tmpdir(), 'music-core-list-test-'));
let module;
try {
  await build({stdin: {contents: `export * from './src/listPage'; export { PlaybackQueue } from './src/playback/PlaybackView';
      export { default as ListPagination } from './src/ListPagination';
      export { createElement } from 'react'; export { renderToStaticMarkup } from 'react-dom/server';`,
    resolveDir: fileURLToPath(new URL('..', import.meta.url))},
    bundle: true, platform: 'node', format: 'esm', outfile: join(temp, 'test.mjs'), jsx: 'automatic',
    banner: {js: "import {createRequire} from 'node:module'; const require = createRequire(import.meta.url);"}});
  module = await import(pathToFileURL(join(temp, 'test.mjs')));
} finally {
  assert.equal(dirname(resolve(temp)), resolve(tmpdir()));
  assert.ok(basename(temp).startsWith('music-core-list-test-'));
  await rm(temp, {recursive: true, force: true});
}
const { pageOffset, selectPage, ListPagination, PlaybackQueue, createElement, renderToStaticMarkup } = module;

test('page selection retains other pages and handles the same asset on both pages', () => {
  let selected = selectPage(new Set(['page-one', 'duplicate']), ['duplicate', 'page-two'], true);
  assert.deepEqual([...selected], ['page-one', 'duplicate', 'page-two']);
  selected = selectPage(selected, ['duplicate', 'page-two'], false);
  assert.deepEqual([...selected], ['page-one']);
});

test('removing the only last-page item returns to the preceding page without losing bounds', () => {
  assert.equal(pageOffset(4900, 5000), 4900);
  assert.equal(pageOffset(4900, 4900), 4800);
  assert.equal(pageOffset(100, 100), 0);
  assert.equal(pageOffset(4900, 0), 0);
  assert.equal(pageOffset(4123, 5000), 4100);
});

test('large page counts render a bounded control and small lists keep their page choices', () => {
  const render = (total, offset) => renderToStaticMarkup(createElement(ListPagination, {
    total, offset, size: 20, label: '아티스트 페이지', change: () => {},
  }));
  const short = render(400, 20);
  assert.equal((short.match(/<option\b/g) || []).length, 20);
  assert.doesNotMatch(short, /type="number"/);

  const long = render(50000, 24980);
  assert.doesNotMatch(long, /<option\b/);
  assert.match(long, /type="number"[^>]*min="1"[^>]*max="2500"/);
  assert.match(long, /aria-label="아티스트 페이지 번호"[^>]*value="1250"/);
  assert.match(long, /aria-label="아티스트 페이지 이동"/);
});

test('5000-entry real queue renders 100 rows around current occurrence and keeps absolute action numbers', () => {
  const track = {id: 'repeated-track', available: true, metadata: {title: 'Repeated', artist: ['Artist'], duration: 180}};
  const queue = Array.from({length: 5000}, (_, i) => ({id: `entry-${i}`, asset_id: track.id, track, origin: {kind: 'static'}}));
  const state = {id: 'session', queue, queue_count: queue.length, current: queue[4123], current_entry_id: queue[4123].id,
    observed_state: 'paused', output: {connected: false}, position: 0};
  const html = renderToStaticMarkup(createElement(PlaybackQueue, {client: {state, sessions: [], connected: true}, api: () => {}, run: () => {}, changed: () => {}}));
  assert.equal((html.match(/class="queue-number tabular"/g) || []).length, 100);
  assert.match(html, /aria-label="4101번 큐 항목 재생"/);
  assert.match(html, /aria-label="4200번 큐 항목 재생"/);
  assert.doesNotMatch(html, /aria-label="4201번 큐 항목 재생"/);
  assert.equal((html.match(/aria-current="true"/g) || []).length, 1);
  assert.match(html, /start="4101"/);
});
