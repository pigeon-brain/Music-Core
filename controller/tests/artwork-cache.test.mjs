import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const compiled = await build({entryPoints:[fileURLToPath(new URL('../src/artworkCache.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const cache = await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
const response = () => new Response(new Blob(['image'],{type:'image/png'}));

test('simultaneous consumers and remounts reuse one request, with separate identities and sizes',async()=>{
  cache.clearArtworkCache(); let calls=0;
  globalThis.fetch=async()=>{calls++;return response();};
  const a=cache.acquireArtwork('/art?size=384','token','one'), b=cache.acquireArtwork('/art?size=384','token','one');
  assert.equal(await a.loaded,await b.loaded); assert.equal(calls,1);
  a.release();b.release();
  const again=cache.acquireArtwork('/art?size=384','token','one');await again.loaded; assert.equal(calls,1);again.release();
  for(const [url,token,user] of [['/art?size=960','token','one'],['/art?size=384','token','two'],['/art?size=384','new','one']]) {
    const entry=cache.acquireArtwork(url,token,user);await entry.loaded;entry.release();
  }
  assert.equal(calls,4);
});
test('negative covers are cached, but auth and network errors can retry',async()=>{
  cache.clearArtworkCache();let calls=0;
  globalThis.fetch=async()=>{calls++;return new Response(null,{status:calls===1?401:204});};
  for(let i=0;i<3;i++){const item=cache.acquireArtwork('/missing','','a');assert.equal(await item.loaded,'');item.release();}
  assert.equal(calls,2);
});
test('temporary failures are distinguished from absent artwork, access denial and invalid content',async()=>{
  cache.clearArtworkCache();
  for(const [status,expected] of [[204,false],[401,false],[403,false],[404,false],[408,true],[429,true],[500,true],[503,true]]){
    globalThis.fetch=async()=>new Response(null,{status});
    const lease=cache.acquireArtwork('/status/'+status,'','a');
    assert.equal(await lease.loaded,'');assert.equal(lease.retryable(),expected,`HTTP ${status}`);lease.release();
  }
  globalThis.fetch=async()=>{throw new TypeError('Network unavailable');};
  const network=cache.acquireArtwork('/network','','a');await network.loaded;assert.equal(network.retryable(),true);network.release();
  globalThis.fetch=async()=>new Response('not an image',{headers:{'Content-Type':'text/html'}});
  const invalid=cache.acquireArtwork('/invalid','','a');await invalid.loaded;assert.equal(invalid.retryable(),false);invalid.release();
  cache.clearArtworkCache();
});
test('a failed image decode removes only that blob and preserves other consumers until release',async()=>{
  cache.clearArtworkCache();let calls=0;globalThis.fetch=async()=>{calls++;return response();};
  const first=cache.acquireArtwork('/decode','','a'),shared=cache.acquireArtwork('/decode','','a');
  const source=await first.loaded;await shared.loaded;
  cache.invalidateArtwork(cache.artworkKey('/decode','','a'),'different-blob');
  assert.equal(cache.cachedArtwork(cache.artworkKey('/decode','','a')),source);
  cache.invalidateArtwork(cache.artworkKey('/decode','','a'),source);
  const retry=cache.acquireArtwork('/decode','','a');assert.notEqual(await retry.loaded,source);assert.equal(calls,2);
  first.release();shared.release();retry.release();cache.clearArtworkCache();
});
test('a cache clear during an in-flight request cannot repopulate the old identity',async()=>{
  cache.clearArtworkCache();let resolve;
  globalThis.fetch=()=>new Promise(r=>resolve=r);
  const item=cache.acquireArtwork('/late','old','a');
  await new Promise(r=>setTimeout(r,0)); cache.clearArtworkCache();item.release();resolve(response());await item.loaded;
  assert.equal(cache.cachedArtwork(cache.artworkKey('/late','old','a')),'');
});
test('concurrency is bounded and active images survive inactive LRU eviction',async()=>{
  cache.clearArtworkCache();let active=0,peak=0;
  globalThis.fetch=async()=>{active++;peak=Math.max(peak,active);await new Promise(r=>setTimeout(r,1));active--;return response();};
  const pinned=cache.acquireArtwork('/pinned','','a');await pinned.loaded;
  const items=Array.from({length:210},(_,i)=>cache.acquireArtwork('/'+i,'','a'));
  await Promise.all(items.map(async item=>{await item.loaded;item.release();}));
  assert.ok(peak<=6);assert.ok(cache.cachedArtwork(cache.artworkKey('/pinned','','a')));
  assert.equal(cache.cachedArtwork(cache.artworkKey('/0','','a')),'');
  pinned.release();cache.clearArtworkCache();
});

test('tiny compressed covers still evict by decoded pixel estimate; oversized active cover is released safely',async()=>{
  cache.clearArtworkCache();globalThis.fetch=async()=>response();
  for(let i=0;i<12;i++){
    const lease=cache.acquireArtwork('/large/'+i,'','a',960);await lease.loaded;lease.release();
  }
  assert.ok(cache.artworkCacheStats().rgbaEstimateBytes<=cache.artworkCacheLimits.rgbaEstimateBytes);
  assert.equal(cache.cachedArtwork(cache.artworkKey('/large/0','','a')),'');
  const lease=cache.acquireArtwork('/oversized','','a');await lease.loaded;
  cache.recordArtworkDimensions(cache.artworkKey('/oversized','','a'),4096,4096);
  assert.ok(cache.cachedArtwork(cache.artworkKey('/oversized','','a')));
  lease.release();
  assert.equal(cache.cachedArtwork(cache.artworkKey('/oversized','','a')),'');
  assert.equal(cache.artworkCacheStats().users,0);cache.clearArtworkCache();
});
test('unused covers expire without another request while a visible cover stays leased',async t=>{
  cache.clearArtworkCache();t.mock.timers.enable({apis:['setTimeout','Date']});globalThis.fetch=async()=>response();
  const a=cache.acquireArtwork('/idle','','a'),b=cache.acquireArtwork('/visible','','a');await Promise.all([a.loaded,b.loaded]);a.release();
  t.mock.timers.tick(20001);
  assert.ok(cache.cachedArtwork(cache.artworkKey('/idle','','a')),'recent covers survive a brief browse away');
  t.mock.timers.tick(5*60000);
  assert.equal(cache.cachedArtwork(cache.artworkKey('/idle','','a')),'');
  assert.ok(cache.cachedArtwork(cache.artworkKey('/visible','','a')));b.release();cache.clearArtworkCache();
});
