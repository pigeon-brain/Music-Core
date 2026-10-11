import test from 'node:test';
import assert from 'node:assert/strict';
import 'fake-indexeddb/auto';
import {build} from 'esbuild';
const compiled=await build({stdin:{contents:"export {CoreContinuity} from './src/playback/coreContinuity'; export {PlayerStore} from './src/api/playerStore'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {CoreContinuity,PlayerStore}=await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
globalThis.location={hostname:'localhost'};
const hash='a'.repeat(64),asset='01010101-0101-4101-8101-010101010101';
const resource={id:asset,sha256:hash,bytes:400,content_url:'/api/offline/assets/'+asset+'/content?revision='+hash};
const track={...resource,library_id:'library',available:true,metadata:{title:'fixture',duration:180}};
function state(){const entries=['first','duplicate'].map(id=>({id,asset_id:asset,track}));return {id:'core-session',name:'Core',version:10,queue_version:3,
  transport_revision:7,seek_revision:6,playback_id:'current',current_entry_id:'first',current:entries[0],queue:entries,queue_count:2,
  repeat_mode:'all',shuffled:false,desired_state:'playing',observed_state:'playing',desired_position:0,position:0,
  output:{id:'browser',label:'Windows',generation:2,connected:true},server_time:1};}
async function setup({claimedDelay,changed,manifest}={}) {
  const calls=[],files=new Set();let remoteState=state();
  globalThis.window=new EventTarget();window.MusicCoreHost={request:async(action,body)=>{
    if(action==='core-media-download'){files.add(body.spec.sha256);return {bytes:400,sha256:body.spec.sha256};}
    if(action==='core-media-ticket')return {url:files.has(body.sha256)?'music-core-file://player/stream?revision='+body.sha256:null};
    if(action==='core-media-trim'){for(const h of files)if(!body.retained.includes(h))files.delete(h);return {};}
    throw Error(action);
  }};
  const remote=async(path,method,body)=>{
    calls.push({path,method,body});
    if(path==='/status')return {user_id:'fixture-reader'};
    if(path==='/offline/manifest')return manifest??{items:[track],order:[asset,asset],unavailable:[],pending_remote:[]};
    if(path.endsWith('/output/ticket'))return {url:'/api/media/fixture',entry_id:remoteState.current_entry_id,playback_id:remoteState.playback_id};
    if(path.endsWith('/output/claim')) {
      assert.equal(body.takeover,false);assert.equal(body.expected_version,remoteState.version);
      await claimedDelay?.();remoteState={...remoteState,version:remoteState.version+1,output:{...remoteState.output,connected:true,generation:3}};
      return {session:remoteState,lease_token:'online-lease',lease_seconds:15,receipt:{command_id:body.command_id},duplicate:false};
    }
    if(path.endsWith('/commands')) {
      assert.equal(body.expected_version,remoteState.version);
      remoteState={...remoteState,version:remoteState.version+1};return {session:remoteState};
    }
    return remoteState;
  };
  const connection=crypto.randomUUID(),c=new CoreContinuity(remote,connection,'fixture-credential');
  await c.api('/player/offline','POST',{action:'save',source:{asset_ids:[asset]},name:'saved'});
  c.remember(resource);const original=state();remoteState={...original,output:{...original.output,connected:false},...changed};
  calls.length=0;
  return {c,connection,original,calls,files,setRemote:s=>remoteState=s,setManifest:m=>manifest=m};
}
test('Core saved originals preserve duplicate occurrences and unique byte accounting',async()=>{
 const x=await setup();const value=await x.c.api('/player/offline');
 assert.equal(value.plans[0].bytes,400);assert.deepEqual(value.plans[0].trackIds,[hash,hash]);
 const claim=await x.c.detach(x.original,37,true);assert.equal(claim.session.device_offline,true);
 assert.deepEqual(claim.session.queue.map(e=>e.id),['first','duplicate']);assert.equal(claim.session.position,37);
 assert.equal(claim.session.repeat_mode,'all');assert.equal(claim.session.desired_state,'playing');
 const next=await x.c.api('/playback/sessions/'+claim.session.id+'/commands','POST',{action:'next',expected_version:claim.session.version,command_id:'next'});
 assert.equal(next.session.current_entry_id,'duplicate');assert.equal(x.calls.length,0);
});
test('missing or mismatched current original never starts a detached queue',async()=>{
 const x=await setup();x.c.remember({...resource,sha256:'b'.repeat(64)});
 assert.equal(await x.c.detach(x.original,37,true),null);assert.equal(x.c.active,false);
 x.c.remember(resource);x.files.clear();assert.equal(await x.c.detach(x.original,37,true),null);
});
test('paused device remains paused when switching to saved original and returning online',async()=>{
 const x=await setup();await x.c.detach(x.original,37,false);
 const result=await x.c.reconnect(()=>37,()=>false);assert.ok(result);
 assert.deepEqual(x.calls.filter(c=>c.path.endsWith('/commands')).map(c=>c.body.action),['select','seek']);
 assert.equal(x.calls.find(c=>c.body?.action==='seek').body.position,37);assert.equal(x.c.active,false);
});
test('sleep blocking preserves silence on automatic return',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);
 assert.ok(await x.c.reconnect(()=>39,()=>true));
 assert.ok(!x.calls.some(c=>c.body?.action==='play'));
});
for(const change of ['owner','queue','transport'])test(`remote ${change} changes do not claim or alter Core`,async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);
 const s={...x.original,output:{...x.original.output,connected:false}};
 if(change==='owner')s.output={id:'other',connected:true,generation:3};
 if(change==='queue')s.queue_version++;
 if(change==='transport')s.transport_revision++;
 x.setRemote(s);assert.equal(await x.c.reconnect(()=>37,()=>false),null);
 assert.ok(x.c.active);assert.equal(x.calls.length,1);assert.equal(x.calls[0].method,undefined);
});
test('pause during an in-flight return prevents stale play and releases the newly claimed output',async()=>{
 let release;const x=await setup({claimedDelay:()=>new Promise(r=>{release=r;})});
 const claim=await x.c.detach(x.original,37,true);const pending=x.c.reconnect(()=>37,()=>false);
 await new Promise(r=>setImmediate(r));
 await x.c.api('/playback/sessions/'+claim.session.id+'/commands','POST',{action:'pause',expected_version:claim.session.version,command_id:'pause'});
 release();assert.equal(await pending,null);
 assert.ok(!x.calls.some(c=>c.body?.action==='play'));assert.ok(x.calls.some(c=>c.body?.action==='release_output'));
});
test('closing the selected account cancels a queued offline continuation',async()=>{
 const x=await setup();x.c.close();assert.equal(await x.c.detach(x.original,37,true),null);
});
test('removing a plan never removes the saved original used by an active queue',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);
 const value=await x.c.api('/player/offline');
 await x.c.api('/player/offline','POST',{action:'remove',id:value.plans[0].id});
 await x.c.api('/player/offline','POST',{action:'trim'});
 assert.ok(x.files.has(hash));
 x.c.cancelDetach();await x.c.api('/player/offline','POST',{action:'trim'});assert.ok(!x.files.has(hash));
});
test('retrying a local next command does not advance twice and conflicting receipts are rejected',async()=>{
 const x=await setup();const claim=await x.c.detach(x.original,37,true);
 const path='/playback/sessions/'+claim.session.id+'/commands',body={action:'next',expected_version:claim.session.version,command_id:'retry'};
 const once=await x.c.api(path,'POST',body),twice=await x.c.api(path,'POST',body);
 assert.equal(twice.duplicate,true);assert.equal(twice.session.current_entry_id,once.session.current_entry_id);
 await assert.rejects(x.c.api(path,'POST',{...body,action:'pause'}),/같은 명령/);
});
test('Core startup recovery returns the unchanged occurrence without treating a competing edit as recovery',async()=>{
 for(const competing of [false,true]) {
  const x=await setup();await x.c.detach(x.original,37,false);
  x.setRemote({...x.original,version:x.original.version+1,transport_revision:x.original.transport_revision+1,
    seek_revision:x.original.seek_revision+(competing?2:1),desired_state:'paused',observed_state:'offline',
    output:{...x.original.output,connected:false,generation:x.original.output.generation+1}});
  assert.equal(!!await x.c.reconnect(()=>37,()=>false),!competing);
  assert.equal(x.calls.some(c=>c.path.endsWith('/output/claim')),!competing);
 }
});
test('identical original bytes retain separate asset metadata and queue identity',async()=>{
 const other='02020202-0202-4202-8202-020202020202';
 const second={...track,id:other,metadata:{...track.metadata,title:'different metadata'}};
 const x=await setup({manifest:{items:[track,second],order:[asset,other],pending_remote:[],unavailable:[]}});
 const plan=(await x.c.api('/player/offline')).plans[0];
 const manual=await x.c.api('/player/offline','POST',{action:'play',id:plan.id,client_id:'browser'});
 assert.deepEqual(manual.session.queue.map(e=>e.asset_id),[asset,other]);
 assert.deepEqual(manual.session.queue.map(e=>e.track.metadata.title),['fixture','different metadata']);
 x.c.cancelDetach();
 const original={...x.original,queue:[x.original.queue[0],{...x.original.queue[1],asset_id:other,track:second}]};
 x.c.remember(resource);assert.ok(await x.c.detach(original,37,true));
 const local=await x.c.api('/playback/current');
 const next=await x.c.api('/playback/sessions/'+local.id+'/commands','POST',{action:'next',expected_version:local.version,command_id:'next-other'});
 assert.ok((await x.c.api('/playback/sessions/'+local.id+'/output/ticket','POST',{})).url);
 assert.equal(next.session.current.asset_id,other);
});
test('an older saved plan keeps its original revision after the same asset is saved again',async()=>{
 const x=await setup(),old=(await x.c.api('/player/offline')).plans[0];
 const latest={...track,sha256:'b'.repeat(64),metadata:{...track.metadata,title:'new revision'}};
 x.setManifest({items:[latest],order:[asset],pending_remote:[],unavailable:[]});
 await x.c.api('/player/offline','POST',{action:'save',name:'new',source:{asset_ids:[asset]}});
 const original=await x.c.api('/player/offline','POST',{action:'play',id:old.id,client_id:'browser'});
 assert.equal(original.session.current.track.metadata.title,'fixture');
 assert.match((await x.c.api('/playback/sessions/'+original.session.id+'/output/ticket','POST',{})).url,new RegExp(hash));
});
for(const cachedUser of [true,false])test(`cold startup preserves saved music and history (${cachedUser?'cached user':'older library'})`,async t=>{
 const x=await setup();
 if(cachedUser)await x.c.api('/status');
 const plan=(await x.c.api('/player/offline')).plans[0];x.c.close();
 let online=false,clock=1000;const calls=[];
 t.mock.method(performance,'now',()=>clock);
 const remote=async(path,method,body)=>{
  calls.push({path,method,body});
  if(!online)throw Object.assign(Error('Core unavailable'),{status:503});
  if(path==='/status')return {user_id:'fixture-reader'};
  if(path==='/offline/history')return {ok:true};
  throw Error('Unexpected remote action '+path);
 };
 const fresh=new CoreContinuity(remote,x.connection,'fixture-credential');
 assert.equal((await fresh.api('/player/offline')).plans[0].id,plan.id);
 const claim=await fresh.api('/player/offline','POST',{action:'play',id:plan.id,client_id:'browser'});
 assert.equal(claim.session.device_offline,true);
 assert.deepEqual(claim.session.queue.map(e=>e.asset_id),[asset,asset]);
 assert.match((await fresh.api('/playback/sessions/'+claim.session.id+'/output/ticket','POST',{})).url,new RegExp(hash));
 const report=position=>fresh.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'playing',position,entry_id:claim.session.current_entry_id,playback_id:claim.session.playback_id,
  transport_revision:claim.session.transport_revision,sequence:position+1});
 await report(0);clock+=1000;await report(1);
 assert.equal((await fresh.api('/player/offline')).pending,1);assert.equal(calls.length,0);
 await fresh.api('/player/offline','POST',{action:'sync'});
 assert.equal((await fresh.api('/player/offline')).pending,1);
 online=true;await fresh.api('/player/offline','POST',{action:'sync'});
 assert.equal((await fresh.api('/player/offline')).pending,0);
 const event=calls.filter(c=>c.path==='/offline/history').at(-1).body;
 assert.equal(event.user_id,'fixture-reader');assert.equal(event.listened_seconds,1);
 if(cachedUser)assert.equal(calls.some(c=>c.path==='/status'),false);
 else assert.equal(calls.filter(c=>c.path==='/status').length,2);
 assert.equal(await fresh.reconnect(()=>1,()=>false),null);
 assert.equal(calls.some(c=>c.path.endsWith('/output/claim')),false);
 const other=new CoreContinuity(remote,x.connection,'different-credential');
 assert.equal((await other.api('/player/offline')).plans.length,0);
});
test('cold startup never replaces the queue when a saved original is missing',async()=>{
 const x=await setup(),plan=(await x.c.api('/player/offline')).plans[0];x.c.close();x.files.clear();
 const fresh=new CoreContinuity(async()=>{throw Error('Core offline');},x.connection,'fixture-credential');
 await assert.rejects(fresh.api('/player/offline','POST',{action:'play',id:plan.id,client_id:'browser'}),/저장 파일/);
 assert.equal(fresh.active,false);assert.equal((await fresh.api('/player/offline')).plans.length,1);
});

const offlineRemote=async()=>{throw Error('A cold device must not contact Core');};
const device=(x,credential='fixture-credential')=>new CoreContinuity(offlineRemote,x.connection,credential);
async function localCommand(c,action,values={}) {
 const s=await c.api('/playback/current');
 return c.api('/playback/sessions/'+s.id+'/commands','POST',{action,expected_version:s.version,command_id:crypto.randomUUID(),...values});
}
test('reopening saved music restores the exact duplicate occurrence, order and position only after a click',async()=>{
 const x=await setup(),claim=await x.c.detach(x.original,37,true);
 await localCommand(x.c,'shuffle',{shuffled:true});await localCommand(x.c,'next');await localCommand(x.c,'seek',{position:37.4});
 await localCommand(x.c,'pause');const before=await x.c.api('/playback/current');x.c.close();
 const fresh=device(x),summary=await fresh.api('/player/offline');
 assert.equal(fresh.active,false);assert.equal(summary.resume.index,1);assert.equal(summary.resume.position,37.4);
 assert.equal(summary.resume.count,2);assert.equal(summary.resume.available,true);
 assert.equal((await device(x,'other-account').api('/player/offline')).resume,null);
 const resumed=await fresh.api('/player/offline','POST',{action:'resume',client_id:'new-browser'});
 assert.deepEqual(resumed.session.queue.map(e=>e.id),before.queue.map(e=>e.id));
 assert.equal(resumed.session.current_entry_id,before.current_entry_id);assert.equal(resumed.session.position,37.4);
 assert.equal(resumed.session.repeat_mode,'all');assert.equal(resumed.session.shuffled,true);
 assert.equal(resumed.session.desired_state,'playing');assert.equal(resumed.session.output.id,'new-browser');
 assert.notEqual(resumed.session.id,claim.session.id);assert.notEqual(resumed.lease_token,claim.lease_token);
 assert.notEqual(resumed.session.playback_id,claim.session.playback_id);
 assert.equal(await fresh.reconnect(()=>38,()=>false),null);
 await localCommand(fresh,'shuffle',{shuffled:false});
 assert.deepEqual((await fresh.api('/playback/current')).queue.map(e=>e.id),['first','duplicate']);
});
test('last saved queue pins its older original after the same asset is stored again',async()=>{
 const x=await setup(),old=(await x.c.api('/player/offline')).plans[0];
 await x.c.api('/player/offline','POST',{action:'play',id:old.id,client_id:'browser'});await localCommand(x.c,'seek',{position:23});
 x.c.close();const latest={...track,sha256:'b'.repeat(64),metadata:{...track.metadata,title:'new original'}};
 x.c.open();x.setManifest({items:[latest],order:[asset],pending_remote:[],unavailable:[]});
 await x.c.api('/player/offline','POST',{action:'save',name:'latest',source:{asset_ids:[asset]}});
 const fresh=device(x),resumed=await fresh.api('/player/offline','POST',{action:'resume',client_id:'browser'});
 assert.equal(resumed.session.current.track.metadata.title,'fixture');assert.equal(resumed.session.position,23);
 assert.match((await fresh.api('/playback/sessions/'+resumed.session.id+'/output/ticket','POST',{})).url,new RegExp(hash));
});
test('missing resume original preserves the checkpoint and plans without releasing online output',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);x.c.close();x.files.clear();
 const fresh=device(x);
 await assert.rejects(fresh.api('/player/offline','POST',{action:'resume',client_id:'browser',release:{id:'online',version:10}}),/저장 파일/);
 assert.equal(fresh.active,false);const failed=await fresh.api('/player/offline');
 assert.equal(failed.resume.position,37);assert.equal(failed.plans.length,1);
 x.files.add(hash);const resumed=await fresh.api('/player/offline','POST',{action:'resume',client_id:'browser'});
 assert.equal(resumed.session.position,37);
});
test('forgetting the last queue preserves saved originals, plans and listening history',async t=>{
 const x=await setup();let clock=1000;t.mock.method(performance,'now',()=>clock);
 const claim=await x.c.detach(x.original,37,true),report=position=>x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
   state:'playing',position,entry_id:claim.session.current_entry_id,playback_id:claim.session.playback_id});
 await report(37);clock+=2000;await report(39);x.c.close();
 const fresh=device(x),before=await fresh.api('/player/offline');assert.equal(before.pending,1);
 const after=await fresh.api('/player/offline','POST',{action:'forget-resume'});
 assert.equal(after.resume,null);assert.equal(after.pending,1);assert.deepEqual(after.plans,before.plans);assert.ok(x.files.has(hash));
 assert.equal((await device(x).api('/player/offline')).resume,null);
});
test('stale reports never overwrite the current occurrence; playing checkpoints use a small cursor',async t=>{
 const x=await setup();let clock=1000;t.mock.method(performance,'now',()=>clock);
 const writes=[],full=PlayerStore.prototype.setMany,small=PlayerStore.prototype.set;
 t.mock.method(PlayerStore.prototype,'setMany',async function(values){writes.push(values);return full.call(this,values);});
 t.mock.method(PlayerStore.prototype,'set',async function(key,value){writes.push([[key,value]]);return small.call(this,key,value);});
 const claim=await x.c.detach(x.original,0,true);writes.length=0;
 for(let n=1;n<=10;n++) {clock+=1000;await x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'playing',position:n,entry_id:'first',playback_id:claim.session.playback_id});}
 assert.equal(writes.filter(v=>v.some(([key])=>key==='core-resume-position')).length,2);
 assert.ok(writes.every(v=>v.every(([key])=>key!=='core-resume')));
 await localCommand(x.c,'pause');
 await x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'paused',position:10,entry_id:'first',playback_id:claim.session.playback_id});writes.length=0;
 for(let n=0;n<10;n++){clock+=1000;await x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'paused',position:10,entry_id:'first',playback_id:claim.session.playback_id});}
 assert.equal(writes.length,0);
 await localCommand(x.c,'next');await localCommand(x.c,'seek',{position:17});
 const old=await x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'paused',position:99,entry_id:'first',playback_id:claim.session.playback_id});
 assert.equal(old.accepted,false);assert.equal(old.session.position,17);x.c.close();
 const summary=await device(x).api('/player/offline');assert.equal(summary.resume.index,1);assert.equal(summary.resume.position,17);
});
test('a failed checkpoint leaves playback usable and surfaces the error until a later save succeeds',async t=>{
 const x=await setup();const write=PlayerStore.prototype.setMany;let fail=true;
 t.mock.method(PlayerStore.prototype,'setMany',async function(values){if(fail&&values.some(([key])=>key==='core-resume'))throw Error('fixture storage full');return write.call(this,values);});
 const claim=await x.c.detach(x.original,37,true);assert.equal(claim.session.desired_state,'playing');
 assert.match((await x.c.api('/player/offline')).resume_error,/storage full/);
 fail=false;await x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'paused',position:37,entry_id:claim.session.current_entry_id,playback_id:claim.session.playback_id});
 assert.equal((await x.c.api('/player/offline')).resume_error,null);
 x.c.close();assert.equal((await device(x).api('/player/offline')).resume.position,37);
});
test('a mismatched persisted position is rejected without starting or deleting the last queue',async t=>{
 const x=await setup(),write=PlayerStore.prototype.setMany;
 t.mock.method(PlayerStore.prototype,'setMany',async function(values){return write.call(this,values.map(([key,value])=>
  [key,key==='core-resume-position'&&value?{...value,entry_id:'not-this-occurrence'}:value]));});
 await x.c.detach(x.original,37,true);x.c.close();const fresh=device(x);
 const summary=await fresh.api('/player/offline');assert.equal(summary.resume,null);assert.match(summary.resume_error,/마지막 큐/);
 await assert.rejects(fresh.api('/player/offline','POST',{action:'resume',client_id:'browser'}),/마지막 큐/);
 assert.equal(fresh.active,false);assert.equal(summary.plans.length,1);
 assert.equal((await fresh.api('/player/offline','POST',{action:'forget-resume'})).resume_error,null);
});
test('closing an account during native resume verification cancels playback and keeps its saved queue',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);x.c.close();const fresh=device(x);
 const originalRequest=window.MusicCoreHost.request;let release;
 window.MusicCoreHost.request=async(action,body)=>{if(action==='core-media-ticket')await new Promise(r=>{release=r;});return originalRequest(action,body);};
 const pending=fresh.api('/player/offline','POST',{action:'resume',client_id:'browser'});await new Promise(r=>setTimeout(r,20));
 assert.ok(release);fresh.close();release();await assert.rejects(pending,{name:'AbortError'});assert.equal(fresh.active,false);
 assert.equal((await device(x).api('/player/offline')).resume.position,37);
});
test('a retry arriving while the checkpoint is writing does not advance the queue twice',async t=>{
 const x=await setup(),claim=await x.c.detach(x.original,37,true),write=PlayerStore.prototype.setMany;let release;
 t.mock.method(PlayerStore.prototype,'setMany',async function(values){await new Promise(r=>{release=r;});return write.call(this,values);});
 const path='/playback/sessions/'+claim.session.id+'/commands',body={action:'next',expected_version:claim.session.version,command_id:'in-flight-next'};
 const pending=x.c.api(path,'POST',body);await new Promise(r=>setImmediate(r));assert.ok(release);
 const duplicate=await x.c.api(path,'POST',body);assert.equal(duplicate.duplicate,true);assert.equal(duplicate.session.current_entry_id,'duplicate');
 release();assert.equal((await pending).session.current_entry_id,'duplicate');
});
test('explicit resume releases only the already owned online output after native verification',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);x.c.close();
 const calls=[],fresh=new CoreContinuity(async(path,method,body)=>{calls.push({path,method,body});return {};},x.connection,'fixture-credential');
 const resumed=await fresh.api('/player/offline','POST',{action:'resume',client_id:'browser',release:{id:'owned-core',version:14}});
 assert.equal(resumed.session.device_offline,true);assert.equal(calls.length,1);
 assert.equal(calls[0].path,'/playback/sessions/owned-core/commands');assert.equal(calls[0].body.action,'release_output');
 assert.equal(calls[0].body.expected_version,14);assert.ok(!calls.some(c=>c.path.endsWith('/output/claim')));
});
