import test from 'node:test';import assert from 'node:assert/strict';import {readFile} from 'node:fs/promises';import ts from 'typescript';
const source=await readFile(new URL('../src/playback/taskbarCard.ts',import.meta.url),'utf8');
const compiled=ts.transpileModule(source,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
const {previewTime,rgbaToBgra}=await import(`data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}`);
test('thumbnail bitmap uses Windows BGRA and never mutates source pixels',()=>{
  const source=new Uint8ClampedArray([255,2,3,255,10,20,30,255]);const copy=source.slice();
  assert.deepEqual([...rgbaToBgra(source)],[3,2,255,255,30,20,10,255]);assert.deepEqual(source,copy);
});
test('elapsed time is finite and supports long tracks',()=>{
  assert.equal(previewTime(125.9),'2:05');assert.equal(previewTime(-5),'0:00');assert.equal(previewTime(Infinity),'0:00');assert.equal(previewTime(3601),'60:01');
});
