import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import ts from 'typescript';
const source = await readFile(new URL('../src/folderBrowserModel.ts', import.meta.url), 'utf8');
const {outputText} = ts.transpileModule(source, {compilerOptions: {target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext}});
const {FolderTreeCache, folderKey, folderRequest} = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);
const location = {library_id: 'remote', path: 'opaque/id?keep=1 & 한글'};
const row = number => ({id: `folder-${number}`, library_id: 'remote', path: `opaque:${number}`, name: 'Same name', has_children: true});
const page = (offset, rows = 100, total = 300) => ({...location, folder_offset: offset, folder_total: total, folders: Array.from({length: rows}, (_, i) => row(offset + i))});

test('opaque remote IDs roundtrip, tree request has zero songs, and refresh is an explicit cache nonce', () => {
  const query = new URL(folderRequest(location, 0, 100, true, '7:retry-2'), 'https://music.example').searchParams;
  assert.equal(query.get('path'), location.path);
  assert.equal(query.get('library_id'), 'remote');
  assert.equal(query.get('limit'), '0');
  assert.equal(query.get('folder_limit'), '100');
  assert.equal(query.get('folder_offset'), '100');
  assert.equal(query.get('refresh'), '7:retry-2');
  assert.notEqual(folderKey(location), folderKey({...location, library_id: 'other'}));
});

test('cache retains at most 24 pages and 100 folder rows per page, never track payloads', () => {
  const cache = new FolderTreeCache();
  for (let index = 0; index < 80; index++) cache.put({...page(0, 500, 500), path: String(index), items: Array(100).fill({metadata: 'large payload'})});
  assert.equal(cache.size, 24);
  assert.equal(cache.snapshot({...location, path: '0'}), null);
  const snapshot = cache.snapshot({...location, path: '79'});
  assert.equal(snapshot.folders.length, 100);
  assert.equal('items' in snapshot, false);
});

test('load more exposes only contiguous cached pages without inferring children from names or paths', () => {
  const cache = new FolderTreeCache();
  cache.put(page(0)); cache.put(page(200));
  assert.equal(cache.snapshot(location).next, 100);
  cache.put(page(100));
  assert.equal(cache.snapshot(location).next, 300);
  assert.equal(cache.snapshot(location).folders.length, 300);
  assert.equal(new Set(cache.snapshot(location).folders.map(folder => folder.name)).size, 1);
});

test('recently used directory survives eviction; a missing first page requests a reload instead of showing partial ancestry', () => {
  const cache = new FolderTreeCache(2);
  cache.put(page(0)); cache.put({...page(0), path: 'other'});
  cache.touch(location); cache.put({...page(0), path: 'new'});
  assert.equal(cache.snapshot({...location, path: 'other'}), null);
  assert.equal(cache.snapshot(location).folders.length, 100);
  cache.put(page(100)); cache.put(page(200));
  assert.equal(cache.snapshot(location), null);
});
