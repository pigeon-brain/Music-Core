import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
import {fileURLToPath} from 'node:url';
const compiled=await build({entryPoints:[fileURLToPath(new URL('../src/unifiedSearchQuery.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'cjs'});
const module={exports:{}};new Function('require','module','exports',compiled.outputFiles[0].text)(createRequire(import.meta.url),module,module.exports);
const {searchMusic}=module.exports;
test('independent sections retain results when one endpoint fails',async()=>{
 const updates=[],calls=[];let resolveTracks;
 const api=(path,method,body,options)=>{calls.push({path,method,body,options});if(path==='/catalog/query')return new Promise(r=>resolveTracks=r);if(path.startsWith('/browse/artists'))return Promise.reject(new Error('private backend path'));return Promise.resolve({items:[{id:'album'}],total:10});};
 const signal=new AbortController().signal;
 const pending=searchMusic(api,'  a & b  ',signal,value=>updates.push(value));
 await new Promise(r=>setImmediate(r));
 assert.equal(updates.at(-1).albums.state,'ready');assert.equal(updates.at(-1).tracks.state,'loading');
 resolveTracks({items:[{id:'track'}],total:8});await pending;
 assert.equal(updates.at(-1).tracks.page.total,8);assert.equal(updates.at(-1).artists.state,'failed');
 assert.doesNotMatch(JSON.stringify(updates),/private backend path/);
 assert.equal(calls.length,3);assert.ok(calls.every(call=>call.options.signal===signal));
 assert.equal(calls[0].body.query,'a & b');assert.equal(new URL(calls[1].path,'https://example.test').searchParams.get('query'),'a & b');
});
test('cancellation suppresses all late results and blank query makes no requests',async()=>{
 const abort=new AbortController(),updates=[];let finish;
 const response=new Promise(r=>finish=r);
 const pending=searchMusic(()=>response,'old query',abort.signal,value=>updates.push(value));
 abort.abort();finish({items:[],total:0});await pending;assert.equal(updates.length,1);
 await searchMusic(()=>assert.fail('blank query cannot query entire library'),' ',new AbortController().signal,value=>assert.equal(value.tracks.state,'ready'));
});
