import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const built=await build({entryPoints:[fileURLToPath(new URL('../src/artworkCache.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const cache=await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].contents).toString('base64')}`);
test('four image slots leave two connections for catalog APIs; old grids release their slots',async()=>{
 const calls=[];
 globalThis.fetch=(url,{signal})=>{
  calls.push(url);
  if(url.startsWith('/current'))return Promise.resolve(new Response(new Blob(['image'],{type:'image/png'})));
  return new Promise((_,reject)=>signal.addEventListener('abort',()=>reject(new Error('aborted')),{once:true}));
 };
 const old=Array.from({length:24},(_,i)=>cache.acquireArtwork('/old/'+i,'','user'));
 await new Promise(resolve=>setTimeout(resolve,0));assert.equal(calls.length,4);
 old.forEach(item=>item.release());
 const current=cache.acquireArtwork('/current','','user');
 const source=await Promise.race([current.loaded,new Promise((_,reject)=>{const timer=setTimeout(()=>reject(Error('Old covers blocked the new grid.')),1000);timer.unref();})]);
 assert.ok(source);await Promise.all(old.map(item=>item.loaded));
 assert.equal(calls.filter(url=>url.startsWith('/old')).length,4);
 current.release();cache.clearArtworkCache();
});
test('immediate remount keeps its pending shared image instead of cancelling it',async()=>{
 let finish,calls=0;
 globalThis.fetch=(_url,{signal})=>{calls++;return new Promise((resolve,reject)=>{finish=resolve;signal.addEventListener('abort',()=>reject(Error('Unexpected cancellation.')),{once:true});});};
 const first=cache.acquireArtwork('/same','','user');await new Promise(resolve=>setTimeout(resolve,0));
 first.release();const second=cache.acquireArtwork('/same','','user');
 await new Promise(resolve=>setTimeout(resolve,0));finish(new Response(new Blob(['image'],{type:'image/png'})));
 assert.ok(await second.loaded);assert.equal(calls,1);second.release();cache.clearArtworkCache();
});

test('visible covers jump ahead of queued prefetches, including a promoted shared request',async()=>{
 cache.clearArtworkCache();const calls=[],finish=[];
 globalThis.fetch=url=>{calls.push(url);return new Promise(resolve=>finish.push(()=>resolve(new Response(new Blob(['image'],{type:'image/png'})))));};
 const running=Array.from({length:4},(_,i)=>cache.acquireArtwork('/running/'+i,'','user'));
 const ahead=Array.from({length:12},(_,i)=>cache.acquireArtwork('/ahead/'+i,'','user',384,false));
 const visible=cache.acquireArtwork('/ahead/11','','user',384,true);
 await new Promise(resolve=>setTimeout(resolve,0));assert.equal(calls.length,4);
 finish.shift()();await running[0].loaded;await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(calls[4],'/ahead/11','the current viewport wins over earlier prefetch work');
 [...running,...ahead,visible].forEach(lease=>lease.release());
 while(finish.length){finish.shift()();await new Promise(resolve=>setTimeout(resolve,0));}
 await Promise.all([...running,...ahead,visible].map(lease=>lease.loaded));
 assert.equal(cache.artworkCacheStats().users,0);cache.clearArtworkCache();
});
