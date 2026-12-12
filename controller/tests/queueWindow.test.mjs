import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import ts from 'typescript';

async function load(name) {
  const source = await readFile(new URL(`../src/playback/${name}.ts`, import.meta.url), 'utf8');
  const {outputText} = ts.transpileModule(source, {compilerOptions: {target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext}});
  return import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);
}

const {queueWindow} = await load('queueWindow');
const settings = {count: 10_000, rowHeight: 56, viewportHeight: 560, scrollTop: 0};

test('mount count stays bounded while scrolling through 10,000 queue occurrences', () => {
  for (let row = 0; row < settings.count; row += 97) {
    const range = queueWindow({...settings, scrollTop: row * settings.rowHeight + 1});
    assert(range.start <= row && range.end > row);
    assert(range.end - range.start <= 19);
    assert.equal(range.offset, range.start * settings.rowHeight);
    assert.equal(range.totalHeight, 560_000);
  }
});

test('half-open bounds include partially visible rows and clamp at both ends', () => {
  assert.deepEqual(queueWindow({...settings, scrollTop: -10}), {
    start: 0, end: 14, offset: 0, totalHeight: 560_000, scrollTop: 0,
  });
  assert.deepEqual(queueWindow({...settings, scrollTop: 113, overscan: 0}), {
    start: 2, end: 13, offset: 112, totalHeight: 560_000, scrollTop: 113,
  });
  assert.deepEqual(queueWindow({...settings, scrollTop: 600_000}), {
    start: 9_986, end: 10_000, offset: 559_216, totalHeight: 560_000, scrollTop: 559_440,
  });
});

test('viewport resizing and queue shrinkage recompute the scroll clamp', () => {
  const old = queueWindow({...settings, scrollTop: 160_000});
  const resized = queueWindow({...settings, viewportHeight: 840, scrollTop: old.scrollTop});
  assert.equal(resized.start, old.start);
  assert.equal(resized.end - old.end, 5);
  const shorter = queueWindow({...settings, count: 12, viewportHeight: 840, scrollTop: old.scrollTop});
  assert.deepEqual(shorter, {start: 0, end: 12, offset: 0, totalHeight: 672, scrollTop: 0});
});

test('empty and unmeasured queues do not mount rows', () => {
  const empty = {start: 0, end: 0, offset: 0, totalHeight: 0, scrollTop: 0};
  assert.deepEqual(queueWindow({...settings, count: 0}), empty);
  assert.deepEqual(queueWindow({...settings, rowHeight: Number.NaN}), empty);
  assert.deepEqual(queueWindow({...settings, viewportHeight: 0}), {...empty, totalHeight: 560_000});
});

test('drop on the last mounted row uses its offscreen neighbor as a move anchor', async () => {
  const {queueMove} = await load('queueMove');
  const ids = Array.from({length: settings.count}, (_, i) => `occurrence-${i}`);
  const {start, end} = queueWindow({...settings, scrollTop: 2_800});
  assert.deepEqual(queueMove(ids, ids[start], ids[end - 1]), {
    entry_id: ids[start], before_entry_id: ids[end],
  });
});
