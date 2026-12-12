import 'fake-indexeddb/auto';
import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
globalThis.window=new EventTarget();
const bundle=await build({stdin:{contents:"export * from './src/homeMix';export * from './src/api/playerStore';export * from './src/api/musicProvider';export * from './src/api/directApi';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {homeTrackMix,homeAlbumMix,decades,decadeRule,tasteRule,tasteSort,PlayerStore,SubsonicProvider,createDirectApi}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].contents).toString('base64'));
const track=(id,year=2021,number=1)=>({id,available:true,metadata:{title:id,year,disc_number:1,track_number:number,favorite:true,rating:4},library_id:'test',user_tags:{}});

test('album mix retains complete album and disc order without duplicates or unavailable tracks',async()=>{
 const calls=[];const api=async(path,method,body)=>{calls.push({path,body});if(path.startsWith('/browse/'))return {items:[{id:'a'},{id:'b'}]};
 return {total:4,items:body.release_id==='a'?[track('a3',2021,3),{...track('a2',2021,2),metadata:{disc_number:2,track_number:1}},track('a1'),{...track('missing'),available:false}]:[track('b2',2021,2),track('b1'),track('a1')]};};
 const rows=await homeAlbumMix(api,{favorite:'true'});assert.deepEqual(rows.map(t=>t.id),['a1','a3','a2','b1','b2']);
 assert.equal(calls.length,3);assert.ok(calls[0].path.includes('favorite=true'));assert.ok(calls[0].path.includes('sort=random'));
});
test('empty or oversized mixes fail before returning a queue',async()=>{
 await assert.rejects(()=>homeTrackMix(async()=>({items:[]}),false),/곡이 없습니다/);
 await assert.rejects(()=>homeAlbumMix(async(path)=>path.startsWith('/browse/')?{items:[{id:'a'}]}:{items:[],total:5001}),/5,000/);
});
test('Core and independent player use the same favorite and decade mix constraints',async()=>{
 const calls=[];const api=async(path,method,body)=>{calls.push({path,body});return {items:path==='/discovery/preview'?[{track:track('a')}]:[track('a')]};};
 await homeTrackMix(api,false,tasteRule('rated'));await homeTrackMix(api,true,decadeRule(1990));
 assert.equal(calls[0].body.recipe.rule.value,4);assert.equal(calls[0].body.recipe.count,30);assert.equal(calls[0].body.recipe.exclude_recent,0);
 assert.deepEqual(calls[1].body.rule.children.map(c=>c.value),[1990,1999]);assert.deepEqual(decades([0,1991,1999,2021,1984,undefined]),[2020,1990,1980]);
});
test('selected mix count is sent to both Core and independent providers without changing existing queue',async()=>{
 globalThis.localStorage={getItem:()=>JSON.stringify({restartPrevious:true,mixCount:100,keepScreenAwake:false})};
 const calls=[];const api=async(path,method,body)=>{calls.push({path,body});return {items:path==='/discovery/preview'?[{track:track('a')}]:[track('a')]};};
 try{await homeTrackMix(api,false);await homeTrackMix(api,true);assert.equal(calls[0].body.recipe.count,100);assert.equal(calls[1].body.count,100);}finally{delete globalThis.localStorage;}
});
test('durable sampling is bounded, filters unavailable tracks and isolates catalog generations',async()=>{
 const store=new PlayerStore('home-sample');const rows=Array.from({length:1000},(_,i)=>track(String(i),i%2?1999:2000));
 rows[0].available=false;await store.indexTracks('home-generation',rows);await store.indexTracks('other-generation',[track('other',1985)]);
 assert.deepEqual(await store.catalogYears('home-generation'),[1999,2000]);
 const sample=await store.catalogSample('home-generation',decadeRule(1990),30);assert.equal(sample.total,500);assert.equal(sample.items.length,30);assert.equal(new Set(sample.items.map(t=>t.id)).size,30);assert.ok(sample.items.every(t=>t.metadata.year===1999));
 const abort=new AbortController();abort.abort();await assert.rejects(()=>store.catalogSample('home-generation',undefined,30,abort.signal),{name:'AbortError'});
});
test('direct home mixes and decade picker reuse durable metadata without new network reads',async()=>{
 let calls=0;const provider=new SubsonicProvider(crypto.randomUUID(),async()=>{calls++;throw Error('unexpected request');});
 const generation=crypto.randomUUID();await provider.store.indexTracks(generation,[track('1991',1991),track('2002',2002)]);await provider.store.set('catalog-index',{generation,count:2,created:Date.now()});
 const api=createDirectApi(provider);assert.deepEqual((await api('/browse/album-facets?years_only=true')).years,[1991,2002]);
 assert.equal((await homeTrackMix(api,true,decadeRule(1990)))[0].id,'1991');assert.equal(calls,0);
});

test('home listening shortcuts use explicit unplayed and long-unheard favorite rules',()=>{
 assert.equal(tasteSort('new-unheard'),'added_at');assert.equal(tasteSort('rediscover'),'total_play_count');
 assert.deepEqual(tasteRule('new-unheard').children.map(c=>[c.field,c.op,c.value]),[['added_at','newer_than_days',30],['total_play_count','eq',0]]);
 const back=tasteRule('rediscover');assert.deepEqual(back.children[0],{kind:'condition',field:'favorite',op:'eq',value:true});
 assert.deepEqual(back.children[1].children.map(c=>[c.field,c.op,c.value]),[['total_last_played','older_than_days',90],['total_last_played','missing',undefined]]);
});
