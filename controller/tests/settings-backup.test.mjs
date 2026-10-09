import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/settingsBackup'; export {nativeRequest} from './src/playback/NativeEndpoint';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {parseDisplayBackup,applyDisplayBackup,nativeRequest}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
const valid={format:'music-core-display-settings',version:1,created:'2026-10-03',preferences:{pageSize:50,collapsed:true,albumView:'list'}};
test('portable import strips unrelated credentials and refuses invalid fields before writes',()=>{
  assert.deepEqual(parseDisplayBackup(JSON.stringify({...valid,token:'private',preferences:{...valid.preferences,token:'private'}})),valid);
  for(const value of [{...valid,version:2},{...valid,preferences:{...valid.preferences,pageSize:999}},{...valid,preferences:{...valid.preferences,collapsed:'true'}},{...valid,preferences:{...valid.preferences,albumView:'unknown'}}])assert.throws(()=>parseDisplayBackup(JSON.stringify(value)));
  assert.throws(()=>parseDisplayBackup('x'.repeat(16385)));assert.throws(()=>parseDisplayBackup('{'));
});
test('restore only touches display keys and rolls back a failed storage write',()=>{
  const data=new Map([['core-token','private'],['music-core-page-size','100'],['music-core.sidebar-collapsed','false']]);
  let failed=false;
  const storage={getItem:k=>data.get(k)??null,setItem:(k,v)=>{if(k==='music-core.album-view'&&!failed){failed=true;throw Error('quota');}data.set(k,v);},removeItem:k=>data.delete(k)};
  const before=new Map(data);assert.throws(()=>applyDisplayBackup(valid,storage));assert.deepEqual(data,before);
  applyDisplayBackup(valid,storage);assert.equal(data.get('core-token'),'private');assert.equal(data.get('music-core-page-size'),'50');assert.equal(data.get('music-core.album-view'),'list');
});
test('v2 restores bounded playback preferences; old backups preserve them; invalid playback is rejected before writing',()=>{
  const playback={restartPrevious:false,restartPreviousSeconds:5,mixCount:200,keepScreenAwake:true};
  const value=parseDisplayBackup(JSON.stringify({...valid,version:2,preferences:{...valid.preferences,playback:{...playback,password:'private'}}}));assert.deepEqual(value.preferences.playback,playback);
  const data=new Map([['core-token','private']]),storage={getItem:k=>data.get(k)??null,setItem:(k,v)=>data.set(k,v),removeItem:k=>data.delete(k)};
  applyDisplayBackup(value,storage);applyDisplayBackup(valid,storage);assert.deepEqual(JSON.parse(data.get('music-core.playback-preferences')),playback);assert.equal(data.get('core-token'),'private');
  assert.throws(()=>parseDisplayBackup(JSON.stringify({...value,preferences:{...value.preferences,playback:{...playback,mixCount:999}}})));
  const before=new Map(data);let failed=false;const rejecting={...storage,setItem:(k,v)=>{if(k==='music-core.playback-preferences'&&!failed){failed=true;throw Error('quota');}data.set(k,v);}};
  assert.throws(()=>applyDisplayBackup({...value,preferences:{...value.preferences,pageSize:20}},rejecting));assert.deepEqual(data,before);
});

test('legacy compact imports as grid and preserves current cover size; v3 round trips stack and cover size',()=>{
  const data=new Map([['music-core.album-cover-size','240'],['core-token','private']]);
  const storage={getItem:k=>data.get(k)??null,setItem:(k,v)=>data.set(k,v),removeItem:k=>data.delete(k)};
  const old=parseDisplayBackup(JSON.stringify({...valid,preferences:{...valid.preferences,albumView:'compact'}}));
  assert.equal(old.preferences.albumView,'grid');applyDisplayBackup(old,storage);
  assert.equal(data.get('music-core.album-view'),'grid');assert.equal(data.get('music-core.album-cover-size'),'240');
  const playback={restartPrevious:true,restartPreviousSeconds:3,mixCount:50,keepScreenAwake:false};
  const current={...valid,version:3,preferences:{...valid.preferences,albumView:'stack',coverSize:180,playback}};
  const parsed=parseDisplayBackup(JSON.stringify({...current,preferences:{...current.preferences,token:'private'}}));assert.deepEqual(parsed,current);
  applyDisplayBackup(parsed,storage);assert.equal(data.get('music-core.album-view'),'stack');assert.equal(data.get('music-core.album-cover-size'),'180');assert.equal(data.get('core-token'),'private');
  for(const coverSize of [undefined,119,301,150.5,'200',null])assert.throws(()=>parseDisplayBackup(JSON.stringify({...current,preferences:{...current.preferences,coverSize}})));
  const before=new Map(data);let failed=false;
  const rejecting={...storage,setItem:(k,v)=>{if(k==='music-core.album-cover-size'&&!failed){failed=true;throw Error('quota');}data.set(k,v);}};
  assert.throws(()=>applyDisplayBackup({...parsed,preferences:{...parsed.preferences,coverSize:200,pageSize:20}},rejecting));assert.deepEqual(data,before);
});
test('leaving display restore cancels the exact Android picker and ignores its late reply',async()=>{
  const posted=[],bridge={onmessage:null,postMessage:raw=>posted.push(JSON.parse(raw))};globalThis.window={MusicCoreNativeBridge:bridge};
  const abort=new AbortController(),first=nativeRequest('document-settings-open',undefined,abort.signal);abort.abort();
  await assert.rejects(first,{name:'AbortError'});assert.equal(posted[1].action,'cancel-document');assert.equal(posted[1].body.request_id,posted[0].id);
  const second=nativeRequest('document-settings-open');
  bridge.onmessage({data:JSON.stringify({id:posted[0].id,result:{content_base64:'stale'}})});
  bridge.onmessage({data:JSON.stringify({id:posted[2].id,result:{cancelled:true}})});
  assert.deepEqual(await second,{cancelled:true});
});
