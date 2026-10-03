import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle = await build({entryPoints:['src/albumQueueActions.ts'],bundle:true,platform:'node',format:'esm',write:false});
const {queueAlbum,queueTracks} = await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
const track=id=>({id,available:true});
function client(){const calls=[];return {calls,replace:async source=>calls.push(['replace',{source}]),act:async(action,values)=>calls.push([action,values])};}

test('album normal commands use revision-guarded collection, never toggle shuffle',async()=>{
  for(const [mode,action] of [['play','replace'],['next','insert_next'],['last','append']]){
    const p=client(),requests=[];
    await queueAlbum(async path=>{requests.push(path);return {items:[track('a')],total:3,offset:0,revision:'v1'};},p,'album',mode);
    assert.equal(requests.length,1);assert.match(requests[0],/limit=1$/);
    assert.deepEqual(p.calls,[[action,{source:{collection:{kind:'album',id:'album',expected_revision:'v1'}}}]]);
  }
});
test('selected tracks preserve album order and input; shuffle affects only the new batch',async()=>{
  const p=client(),ids=['a','b','c'];await queueTracks(p,ids,'next');await queueTracks(p,ids,'last',true);
  assert.deepEqual(p.calls[0],['insert_next',{source:{asset_ids:ids}}]);
  assert.deepEqual([...p.calls[1][1].source.asset_ids].sort(),ids);assert.deepEqual(ids,['a','b','c']);
  assert.equal(p.calls[1][0],'append');
});
test('shuffle lazily reads all album pages and excludes unavailable tracks',async()=>{
  const p=client(),requests=[];
  await queueAlbum(async path=>{requests.push(path);return path.includes('offset=0')?{items:[track('a'),{id:'off',available:false}],offset:0,total:3,revision:'v1'}:{items:[track('b')],offset:2,total:3,revision:'v1'};},p,'album','next',true);
  assert.equal(requests.length,2);assert.deepEqual(p.calls[0][1].source.asset_ids.sort(),['a','b']);
});
test('changed albums, empty albums and excessive batches never change playback',async()=>{
  const p=client();let n=0;
  await assert.rejects(queueAlbum(async()=>++n===1?{items:[track('a')],offset:0,total:2,revision:'v1'}:{items:[track('b')],offset:1,total:2,revision:'v2'},p,'album','last',true),/변경/);
  await assert.rejects(queueAlbum(async()=>({items:[],total:0}),p,'album','play'),/재생 가능한/);
  await assert.rejects(queueTracks(p,[],'play'),/선택/);
  await assert.rejects(queueTracks(p,Array(5001).fill('a'),'last'),/5,000/);
  assert.equal(p.calls.length,0);
});
