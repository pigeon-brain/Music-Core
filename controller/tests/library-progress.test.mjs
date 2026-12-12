import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const result=await build({entryPoints:[fileURLToPath(new URL('../src/libraryStatus.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {scanProgressLabel}=await import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].contents).toString('base64')}`);
test('remote progress uses observed files without inventing zero local reads',()=>{
 const label=scanProgressLabel({stage:'indexing',files_seen:500,bytes_read:1073741824});
 assert.equal(label,'목록 반영 · 확인한 파일 500개 · 1.0 GiB');
});
test('local progress distinguishes seen, parsed, unchanged, and errors',()=>{
 assert.equal(scanProgressLabel({stage:'reading',files_seen:12,files_read:4,unchanged:6,error_count:2}),'파일 확인 · 확인한 파일 12개 · 읽은 파일 4개 · 변경 없음 6개 · 오류 2개');
});
test('absent or invalid counts never imply a successful zero count',()=>{
 assert.equal(scanProgressLabel({}), '');
 assert.equal(scanProgressLabel({files_seen:NaN,files_read:-1,bytes_read:Infinity,error_count:0}), '');
});
