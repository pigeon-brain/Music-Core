import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const compiled=await build({stdin:{contents:"export * from './src/playback/sessionMemory'; export * from './src/playback/queueSearch'; export * from './src/libraryStatus'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {rememberSession,rememberedSession,resumeServerSession,searchQueue,libraryStatus}=await import('data:text/javascript;base64,'+Buffer.from(compiled.outputFiles[0].contents).toString('base64'));
const memory=()=>{const map=new Map();return {getItem:k=>map.get(k)??null,setItem:(k,v)=>map.set(k,v),map};};
test('last server session survives restart and remains isolated by connection and account',()=>{
  const storage=memory();rememberSession(storage,'server-a/owner','session-one');
  assert.equal(rememberedSession(storage,'server-a/owner'),'session-one');
  assert.equal(rememberedSession(storage,'server-b/owner'),null);
  assert.equal(rememberedSession(storage,'server-a/reader'),null);
  rememberSession(storage,'server-a/owner','offline:device');
  assert.equal(rememberedSession(storage,'server-a/owner'),'session-one');
  assert.deepEqual([...storage.map.values()],['session-one']);
});
test('unavailable browser storage and malformed session IDs do not break startup',()=>{
  const blocked={getItem(){throw Error('blocked');},setItem(){throw Error('blocked');}};
  assert.equal(rememberedSession(blocked,'scope'),null);rememberSession(blocked,'scope','session');
  const storage=memory();storage.setItem('music-core.last-session:scope','../../another');assert.equal(rememberedSession(storage,'scope'),null);
});
test('queue filtering preserves duplicate occurrences, original positions, availability and order',()=>{
  const entries=Array.from({length:5000},(_,i)=>({id:'occurrence-'+i,asset_id:i%2?'same':'other',track:{metadata:{title:i===3000||i===4500?'Ｓｏｎｇ 日本':'Other',artist:['Artist'],album:'Live'},available:i!==4500}}));
  const before=structuredClone(entries),result=searchQueue(entries,'song 日本 artist');
  assert.deepEqual(result.map(row=>row.index),[3000,4500]);
  assert.deepEqual(result.map(row=>row.entry.id),['occurrence-3000','occurrence-4500']);
  assert.equal(result[1].entry.track.available,false);assert.deepEqual(entries,before);
  assert.equal(searchQueue(entries,'unknown').length,0);assert.equal(searchQueue(entries,'').length,5000);
});
test('an old successful scan cannot mask a disconnected music folder',()=>{
  assert.equal(libraryStatus({status:'unavailable'},{status:'complete'}),'음악 폴더 연결 끊김');
  assert.equal(libraryStatus({status:'partial'},{status:'running'}),'스캔 중');
});
test('explicit resume uses fresh server state and never claims another output',async()=>{
  let state={id:'session',current:{track:{available:true}},output:{connected:false,id:null},position:37.4},valid=true;
  const calls=[];
  const input={getState:()=>state,valid:()=>valid,refresh:async()=>{},owns:()=>false,prepare:()=>calls.push('prepare'),claim:async()=>calls.push('claim'),play:async()=>calls.push('play'),clientId:'this-device'};
  assert.equal(await resumeServerSession(input),true);assert.deepEqual(calls,['prepare','claim','play']);assert.equal(state.position,37.4);
  calls.length=0;
  await assert.rejects(()=>resumeServerSession({...input,refresh:async()=>{state={...state,output:{connected:true,id:'another-device'}};}}),/다른 기기/);
  assert.deepEqual(calls,[]);
  state={...state,output:{connected:false,id:null}};
  assert.equal(await resumeServerSession({...input,refresh:async()=>{valid=false;}}),false);assert.deepEqual(calls,[]);
  valid=true;
  assert.equal(await resumeServerSession({...input,claim:async()=>{calls.push('claim');valid=false;}}),false);assert.deepEqual(calls,['prepare','claim']);
});
