import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import ts from 'typescript';
const source = await readFile(new URL('../src/playback/queueMove.ts', import.meta.url), 'utf8');
const {outputText} = ts.transpileModule(source, {compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}});
const {queueMove, assertQueueGuard} = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);

test('every drop direction produces the intended final order, including duplicate songs', () => {
  const ids = ['song-A-occurrence-1', 'song-B', 'song-A-occurrence-2', 'song-C'];
  for (let from=0; from<ids.length; from++) for (let to=0; to<ids.length; to++) {
    const command = queueMove(ids, ids[from], ids[to]);
    if (from===to) {assert.equal(command,null); continue;}
    const expected = [...ids]; expected.splice(to,0,...expected.splice(from,1));
    const actual = ids.filter(id=>id!==command.entry_id);
    actual.splice(command.before_entry_id===null ? actual.length : actual.indexOf(command.before_entry_id),0,command.entry_id);
    assert.deepEqual(actual,expected);
  }
});
test('missing or removed drop target cannot move another queue occurrence', () => {
  assert.equal(queueMove(['a','b'],'missing','b'),null);
  assert.equal(queueMove(['a','b'],'a','removed'),null);
});
test('drag snapshot rejects a changed queue or different session before issuing a command', () => {
  const guard={session:'one',version:42};
  assert.doesNotThrow(()=>assertQueueGuard({id:'one',version:42},guard));
  for(const state of [null,{id:'one',version:43},{id:'two',version:42}]) assert.throws(()=>assertQueueGuard(state,guard),/큐가 변경/);
});
