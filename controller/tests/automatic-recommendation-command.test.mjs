import assert from 'node:assert/strict';
import test from 'node:test';
import {build} from 'esbuild';

const bundled=await build({entryPoints:['src/playback/automaticRecommendationCommand.ts'],bundle:true,format:'esm',write:false});
const {enableAutomaticRecommendation}=await import('data:text/javascript;base64,'+Buffer.from(bundled.outputFiles[0].contents).toString('base64'));
const entry={id:'entry-a',asset_id:'asset-a'};
const state=()=>({id:'session',name:'Fixture',version:7,current:entry,current_entry_id:entry.id,repeat_mode:'off',shuffled:false,
  queue:[entry,{id:'duplicate-one',asset_id:'asset-b'},{id:'duplicate-two',asset_id:'asset-b'}]});

test('opening automatic recommendation never disables playback modes or rearranges the queue',async()=>{
 for(const modes of [{repeat_mode:'all'},{shuffled:true}]){
  const initial={...state(),...modes},before=structuredClone(initial);
  const api=()=>assert.fail('no request is allowed with repeat or shuffle on');
  await assert.rejects(enableAutomaticRecommendation(api,()=>initial,initial),/반복과 셔플/);
  assert.deepEqual(initial,before);
 }
});

test('automatic recommendation aborts on analysis failure and on a mode change before saving',async()=>{
 const initial=state(),calls=[];
 const onFailure=async(path)=>{calls.push(path);return {selected:0,warnings:['분석 서버를 연결할 수 없습니다.']};};
 await assert.rejects(enableAutomaticRecommendation(onFailure,()=>initial,initial),/분석 서버/);
 assert.deepEqual(calls,['/discovery/preview']);

 calls.length=0;
 let current=initial;
 const onChange=async(path)=>{
  calls.push(path);
  if(path==='/discovery/preview')return {selected:2,warnings:[]};
  if(path==='/mix/recipes'){current={...initial,shuffled:true};return [];}
  assert.fail('changed shuffle must prevent playback mutation');
 };
 await assert.rejects(enableAutomaticRecommendation(onChange,()=>current,initial),/반복과 셔플/);
 assert.deepEqual(calls,['/discovery/preview','/mix/recipes']);
});

test('automatic recommendation uses the latest version without rewriting concurrent manual entries',async()=>{
 const initial=state(),calls=[];
 let latest=initial;
 const api=async(path,method,body)=>{
  calls.push([path,method]);
  if(path==='/discovery/preview')return {selected:2,warnings:[]};
  if(path==='/mix/recipes')return [];
  if(path==='/mix/recipes/session'){
   latest={...latest,version:8,queue:[entry,{id:'new-manual-next',asset_id:'asset-c'},...latest.queue.slice(1)]};
   return {version:1};
  }
  if(path==='/playback/sessions/session/autodj'){
   assert.equal(body.expected_version,8);
   throw Object.assign(Error('stale controller'),{status:409});
  }
  assert.fail('unexpected queue or mode command');
 };
 await assert.rejects(enableAutomaticRecommendation(api,()=>latest,initial),{status:409});
 assert.deepEqual(calls,[['/discovery/preview','POST'],['/mix/recipes',undefined],['/mix/recipes/session','PUT'],
  ['/playback/sessions/session/autodj','PUT']]);
 assert.deepEqual(latest.queue.map(item=>item.id),['entry-a','new-manual-next','duplicate-one','duplicate-two']);
 assert.equal(latest.repeat_mode,'off');assert.equal(latest.shuffled,false);
});

test('another occurrence of the same track cannot silently become the activation seed',async()=>{
 const initial=state(),calls=[];
 let latest=initial;
 const api=async(path)=>{
  calls.push(path);
  const duplicate={...entry,id:'new-current-occurrence'};
  latest={...initial,current:duplicate,current_entry_id:duplicate.id};
  return {selected:2,warnings:[]};
 };
 await assert.rejects(enableAutomaticRecommendation(api,()=>latest,initial),/재생 곡이 바뀌었습니다/);
 assert.deepEqual(calls,['/discovery/preview']);
});
