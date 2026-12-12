import test from 'node:test';
import assert from 'node:assert/strict';
import 'fake-indexeddb/auto';
import {build} from 'esbuild';
const compiled=await build({stdin:{contents:"export {CoreContinuity} from './src/playback/coreContinuity'; export {PlayerStore} from './src/api/playerStore'; export {offlineDownloadStatus} from './src/playback/offlineDownloadFailure'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {CoreContinuity,PlayerStore,offlineDownloadStatus}=await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
globalThis.location={hostname:'localhost'};
const hash='a'.repeat(64),asset='01010101-0101-4101-8101-010101010101';
const resource={id:asset,sha256:hash,bytes:400,content_url:'/api/offline/assets/'+asset+'/content?revision='+hash};
const track={...resource,library_id:'library',available:true,metadata:{title:'fixture',duration:180}};
function state(){const entries=['first','duplicate'].map(id=>({id,asset_id:asset,track}));return {id:'core-session',name:'Core',version:10,queue_version:3,
  transport_revision:7,seek_revision:6,playback_id:'current',current_entry_id:'first',current:entries[0],queue:entries,queue_count:2,
  repeat_mode:'all',shuffled:false,desired_state:'playing',observed_state:'playing',desired_position:0,position:0,
  output:{id:'browser',label:'Windows',generation:2,connected:true},server_time:1};}
async function setup({claimedDelay,ticketDelay,changed,manifest,remoteFailure}={}) {
  const calls=[],files=new Set();let remoteState=state();
  globalThis.window=new EventTarget();window.MusicCoreHost={request:async(action,body)=>{
    if(action==='core-media-download'){files.add(body.spec.sha256);return {bytes:400,sha256:body.spec.sha256};}
    if(action==='core-media-ticket')return {url:files.has(body.sha256)?'music-core-file://player/stream?revision='+body.sha256:null};
    if(action==='core-media-trim'){for(const h of files)if(!body.retained.includes(h))files.delete(h);return {};}
    if(action==='core-media-prune'){for(const h of body.ids)files.delete(h);return {removed:body.ids};}
    throw Error(action);
  }};
  const remote=async(path,method,body)=>{
    calls.push({path,method,body});
    const failure=remoteFailure?.(path,method,body);
    if(failure)throw failure;
    if(path==='/status')return {user_id:'fixture-reader'};
    if(path==='/offline/manifest'){
      if(manifest instanceof Error)throw manifest;
      return manifest??{items:[track],order:[asset,asset],unavailable:[],pending_remote:[]};
    }
    if(path.endsWith('/output/ticket')){
      await ticketDelay?.();
      return {url:'/api/media/fixture',entry_id:remoteState.current_entry_id,playback_id:remoteState.playback_id};
    }
    if(path.endsWith('/output/claim')) {
      assert.equal(body.takeover,false);assert.equal(body.expected_version,remoteState.version);
      await claimedDelay?.();remoteState={...remoteState,version:remoteState.version+1,output:{...remoteState.output,connected:true,generation:3}};
      return {session:remoteState,lease_token:'online-lease',lease_seconds:15,receipt:{command_id:body.command_id},duplicate:false};
    }
    if(path.endsWith('/commands')) {
      assert.equal(body.expected_version,remoteState.version);
      remoteState={...remoteState,version:remoteState.version+1};
      if(body.action==='select'){
        remoteState.current_entry_id=body.entry_id;
        remoteState.playback_id='fixture-selected';
        remoteState.desired_state=body.play_when_ready===false?'paused':'playing';
        remoteState.position=remoteState.desired_position=0;
      }
      if(body.action==='pause'||body.action==='play')remoteState.desired_state=body.action==='pause'?'paused':'playing';
      if(body.action==='seek')remoteState.position=remoteState.desired_position=body.position;
      return {session:remoteState};
    }
    return remoteState;
  };
  const connection=crypto.randomUUID(),c=new CoreContinuity(remote,connection,'fixture-credential');
  await c.api('/player/offline','POST',{action:'save',source:{asset_ids:[asset]},name:'saved'});
  c.remember(resource);const original=state();remoteState={...original,output:{...original.output,connected:false},...changed};
  calls.length=0;
  return {c,connection,original,calls,files,remote,setRemote:s=>remoteState=s,setManifest:m=>manifest=m};
}
test('Core saved originals preserve duplicate occurrences and unique byte accounting',async()=>{
 const x=await setup();const value=await x.c.api('/player/offline');
 assert.equal(value.plans[0].bytes,400);assert.deepEqual(value.plans[0].trackIds,[hash,hash]);
 assert.deepEqual(value.plan_storage,[{id:value.plans[0].id,stored_bytes:400,shared_bytes:0,reclaimable_bytes:400}]);
 const claim=await x.c.detach(x.original,37,true);assert.equal(claim.session.device_offline,true);
 assert.deepEqual(claim.session.queue.map(e=>e.id),['first','duplicate']);assert.equal(claim.session.position,37);
 assert.equal(claim.session.repeat_mode,'all');assert.equal(claim.session.desired_state,'playing');
 const playing=await x.c.api('/player/offline');
 assert.equal(playing.plan_storage[0].reclaimable_bytes,0);
 assert.equal(playing.trim_bytes,0);
 const next=await x.c.api('/playback/sessions/'+claim.session.id+'/commands','POST',{action:'next',expected_version:claim.session.version,command_id:'next'});
 assert.equal(next.session.current_entry_id,'duplicate');assert.equal(x.calls.length,0);
});
test('Core rolling cache keeps distinct asset metadata for shared hashes and protects saved queues',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline',MiB=1024**2;
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const sample=(id,sha,bytes=20*MiB)=>({...track,id,sha256:sha.repeat(64),bytes,metadata:{title:id}});
 const b=sample('b','b'),alias=sample('alias','b'),d=sample('d','d');
 const e=sample('e','e',8*MiB),f=sample('f','f',8*MiB);
 const manifest=(items,order=items.map(item=>item.id))=>x.setManifest({items,order,unavailable:[],pending_remote:[]});
 const setLimit=size=>api(path,'POST',{action:'rolling-limit',bytes:size*MiB});
 const roll=(items,order=items.map(item=>item.id))=>{
  manifest(items,order);
  return api(path,'POST',{action:'rolling-save',source:{asset_ids:order}});
 };
 const current=async()=> (await api(path)).plans.find(plan=>plan.id==='rolling-offline-cache');
 const request=window.MusicCoreHost.request,downloads=[];
 let fail=false;
 t.mock.method(window.MusicCoreHost,'request',async(action,body)=>{
  if(action!=='core-media-download')return request(action,body);
  downloads.push(body.spec.id);
  if(fail&&body.spec.id===f.id)throw Error('fixture download failed');
  x.files.add(body.spec.sha256);
  return {bytes:body.spec.bytes,sha256:body.spec.sha256};
 });
 await setLimit(32);
 await roll([track]);
 await roll([b,alias],[b.id,alias.id,b.id]);
 assert.deepEqual((await current()).coreAssetIds,[b.id,alias.id,asset]);
 assert.deepEqual((await current()).trackIds,[b.sha256,alias.sha256,hash]);
 assert.equal((await current()).bytes,20*MiB+400);
 const playing=await api(path,'POST',{action:'play',id:(await current()).id,client_id:'fixture'});
 assert.deepEqual(playing.session.queue.map(row=>row.track.metadata.title),[b.id,alias.id,track.metadata.title]);
 await roll([d]);
 assert.deepEqual((await current()).coreAssetIds,[d.id]);
 assert.ok(x.files.has(b.sha256),'a saved queue must keep the shared original');
 assert.ok(x.files.has(hash),'the permanent plan must keep its original');
 fail=true;
 await assert.rejects(roll([e,f]),/fixture download failed/);
 assert.deepEqual((await current()).coreAssetIds,[d.id]);
 assert.equal(x.files.has(e.sha256),false);
 fail=false;
 await assert.rejects(roll([sample('large','1',33*MiB)]),/순환 보관 한도/);
 assert.equal(downloads.includes('large'),false);
 manifest([e]);
 await assert.rejects(api(path,'POST',{action:'rolling-save',source:{asset_ids:[e.id,f.id]}}),/선택한 곡을 모두/);
 assert.deepEqual((await current()).coreAssetIds,[d.id]);
 x.c.close();x.c.open();
 await api(path,'POST',{action:'forget-resume'});
 await api(path,'POST',{action:'auto-refresh'});
 assert.equal(x.files.has(b.sha256),false);
 await setLimit(64);
 await roll([b,alias]);
 assert.deepEqual((await current()).coreAssetIds,[b.id,alias.id,d.id]);
 await setLimit(32);
 assert.deepEqual((await current()).coreAssetIds,[b.id,alias.id]);
 assert.equal(x.files.has(d.sha256),false);
});
test('Core playlist refresh publishes only a fully downloaded revision and keeps older plans playable',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline',playlistId='playlist';
 const {plans:[legacy]}=await api(path);
 const retry=async()=>api(path,'POST',{action:'retry-save',id:(await api(path)).pending_save.id});
 await assert.rejects(api(path,'POST',{action:'refresh',id:legacy.id}),/갱신할 서버 재생목록/);
 await api(path,'POST',{action:'discard-save',id:(await api(path)).pending_save.id});
 const initial=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:playlistId}});
 const linked=initial.plans.find(plan=>plan.playlistId===playlistId);
 const refresh=()=>api(path,'POST',{action:'refresh',id:linked.id});
 const before={items:[track],order:[asset,asset],unavailable:[],pending_remote:[]};
 x.setManifest({...before,pending_remote:[asset]});
 await assert.rejects(refresh(),/원격 음악 원본이 바뀌었습니다/);
 x.setManifest({...before,unavailable:[asset]});
 await assert.rejects(retry(),/연결되지 않은 곡/);
 x.setManifest({...before,items:[],order:[]});
 await assert.rejects(retry(),/비어 있어/);
 assert.deepEqual((await api(path)).plans,initial.plans);

 const newer={...track,sha256:'b'.repeat(64),metadata:{...track.metadata,title:'new revision'}};
 const second={...track,id:'02020202-0202-4202-8202-020202020202',sha256:'c'.repeat(64)};
 x.setManifest({...before,items:[newer,second],order:[second.id,asset,second.id]});
 let fail=true;
 const request=window.MusicCoreHost.request;
 t.mock.method(window.MusicCoreHost,'request',async(action,body)=>{
  if(action==='core-media-download'&&body.spec.id===second.id&&fail)throw Error('connection dropped');
  return request(action,body);
 });
 await assert.rejects(retry(),/connection dropped/);
 const failed=await api(path);
 assert.deepEqual(failed.plans,initial.plans);
 assert.deepEqual(failed.download,{name:'linked',total:2,done:1,error:'connection dropped'});
 assert.equal(failed.used_bytes,800);
 assert.equal(failed.pending_save.done,1);
 assert.deepEqual([...x.files],[hash,newer.sha256]);
 const scope=Buffer.from(await crypto.subtle.digest('SHA-256',new TextEncoder().encode(x.connection+'\nfixture-credential'))).toString('hex');
 const store=new PlayerStore('core:'+scope);
 assert.equal((await store.get('asset:'+asset)).sha256,hash);
 const play=async id=>(await api(path,'POST',{action:'play',id,client_id:'fixture'})).session;
 assert.deepEqual((await play(linked.id)).queue.map(item=>item.track.metadata.title),['fixture','fixture']);
 fail=false;
 const result=await api(path,'POST',{action:'retry-save',id:failed.pending_save.id});
 const updated=result.plans.find(plan=>plan.id===linked.id);
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,{playlist_id:playlistId});
 assert.deepEqual(updated.coreAssetIds,[second.id,asset,second.id]);
 assert.deepEqual(updated.trackIds,[second.sha256,newer.sha256,second.sha256]);
 assert.equal(updated.bytes,800);
 assert.equal(result.download,null);
 assert.equal((await store.get('asset:'+asset)).sha256,newer.sha256);
 assert.deepEqual((await play(legacy.id)).queue.map(item=>item.track.metadata.title),['fixture','fixture']);
 assert.deepEqual((await play(linked.id)).queue.map(item=>item.track.metadata.title),['fixture','new revision','fixture']);
});
test('Core automatic refresh skips unchanged media and updates a changed original revision',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline';
 globalThis.document={hidden:false};
 window.MusicCoreDesktop={platform:'win32',snapshot:async()=>({network:'unmetered'})};
 t.after(()=>{delete globalThis.document;delete window.MusicCoreDesktop;});
 let time=Date.now()+60_000;
 t.mock.method(Date,'now',()=>time);
 const {plans}=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'server-list'}});
 const before=plans.find(plan=>plan.playlistId==='server-list');
 const downloads=[],request=window.MusicCoreHost.request;
 let release,started;
 const pending=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 t.mock.method(window.MusicCoreHost,'request',async(action,body)=>{
  if(action==='core-media-download'){assert.equal(body.connection_id,x.connection);downloads.push(body.spec.sha256);started();await gate;}
  return request(action,body);
 });
 await api(path,'POST',{action:'auto-setting',id:before.id,mode:'unmetered'});
 await api(path,'POST',{action:'auto-refresh'});
 assert.deepEqual(downloads,[]);
 const current=async()=>(await api(path)).plans.find(plan=>plan.id===before.id);
 assert.equal((await current()).updated,before.updated);
 assert.equal((await current()).autoRefresh.last,time);
 time+=6*60*60_000;
 const newer={...track,sha256:'f'.repeat(64)};
 x.setManifest({items:[newer],order:[asset,asset],unavailable:[],pending_remote:[]});
 const refreshing=api(path,'POST',{action:'auto-refresh'});
 await pending;
 try {
  const playing=await api(path,'POST',{action:'play',id:before.id,client_id:'fixture'});
  assert.deepEqual(playing.session.queue.map(entry=>entry.asset_id),[asset,asset]);
  assert.deepEqual((await current()).trackIds,[hash,hash]);
 }finally{release();}
 await refreshing;
 assert.deepEqual(downloads,[newer.sha256]);
 const after=await current();
 assert.deepEqual(after.trackIds,[newer.sha256,newer.sha256]);
 assert.equal(after.autoRefresh.last,time);
 assert.ok(after.updated>before.updated);
});
test('artist-role plans retain their scope and completed files through automatic refresh',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline';
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const source={artist_id:'03030303-0303-4303-8303-030303030303',artist_role:'composer'};
 const manifest=(item)=>({items:[item],order:[item.id],unavailable:[],pending_remote:[]});
 x.setManifest(manifest(track));
 const save=async selection=>(await api(path,'POST',{action:'save',source:selection,name:'Synthetic artist'})).plans;
 const first=(await save(source)).find(plan=>plan.artistSource);
 assert.deepEqual(first.artistSource,source);
 assert.equal(first.autoRefresh,undefined);
 assert.deepEqual((await save(source)).filter(plan=>plan.artistSource).map(plan=>plan.id),[first.id]);
 assert.equal((await save({artist_id:source.artist_id})).filter(plan=>plan.artistSource).length,2);
 await api(path,'POST',{action:'auto-setting',id:first.id,mode:'online'});
 x.setManifest(Object.assign(Error('storage unavailable'),{status:503}));
 await api(path,'POST',{action:'auto-refresh'});
 const saved=async()=>(await api(path)).plans.find(plan=>plan.id===first.id);
 const failed=await saved();
 assert.deepEqual(failed.trackIds,[hash]);
 assert.equal(failed.autoRefresh.failed,true);
 assert.equal(failed.autoRefresh.failure,'connection');
 assert.equal((await api(path,'POST',{action:'play',id:first.id,client_id:'fixture'})).session.current.asset_id,asset);
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,source);

 const now=failed.autoRefresh.next+1;
 t.mock.method(Date,'now',()=>now);
 x.setManifest({items:[],order:[],unavailable:[asset],pending_remote:[]});
 await api(path,'POST',{action:'auto-refresh'});
 assert.deepEqual((await saved()).trackIds,[hash]);
 assert.equal((await saved()).autoRefresh.failure,'source');

 const newTrack={...track,id:'04040404-0404-4404-8404-040404040404',sha256:'d'.repeat(64)};
 x.setManifest(manifest(newTrack));
 await api(path,'POST',{action:'refresh',id:first.id});
 const next=await saved();
 assert.deepEqual(next.artistSource,source);
 assert.deepEqual(next.coreAssetIds,[newTrack.id]);
 assert.deepEqual(next.autoRefresh,{mode:'online',last:now,next:now+6*60*60_000,failed:false});
 assert.ok(x.files.has(hash),'the active older queue must retain its original');
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,source);
});
test('Core favorites require a verified selection and keep a queued original when favorites become empty',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline',source={favorites:true};
 const manifestSource={kind:'FAVORITES',...source};
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 x.setManifest({source:manifestSource,items:[track],order:[asset],unavailable:[],pending_remote:[]});
 const plan=(await api(path,'POST',{action:'save',name:'Favorites',source})).plans.find(plan=>plan.favorites);
 assert.equal(plan.favorites,true);
 assert.equal(plan.autoRefresh.mode,'unmetered');
 const playing=await api(path,'POST',{action:'play',id:plan.id,client_id:'fixture'});
 assert.equal(playing.session.current.asset_id,asset);
 const empty={items:[],order:[],unavailable:[],pending_remote:[]};
 const refresh=()=>api(path,'POST',{action:'refresh',id:plan.id});
 x.setManifest(empty);
 await assert.rejects(refresh(),/좋아요 곡 전체/);
 assert.deepEqual((await api(path)).plans.find(plan=>plan.favorites).trackIds,[hash]);
 x.setManifest({...empty,source:manifestSource});
 const updated=(await api(path,'POST',{action:'retry-save',id:(await api(path)).pending_save.id})).plans.find(plan=>plan.favorites);
 assert.equal(updated.id,plan.id);
 assert.deepEqual(updated.trackIds,[]);
 assert.equal(updated.autoRefresh.failed,false);
 assert.ok(x.files.has(hash),'saved playback queue retains the original');
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,source);
});
test('cleanup keeps the exact original needed by a persisted Core queue until it is forgotten',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline';
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const {plans:[legacy]}=await api(path);
 const {plans}=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'server-list'}});
 const linked=plans.find(plan=>plan.playlistId==='server-list');
 await api(path,'POST',{action:'remove',id:legacy.id});
 await api(path,'POST',{action:'play',id:linked.id,client_id:'fixture'});
 x.c.close();x.c.open();
 const request=window.MusicCoreHost.request,removed=[];
 t.mock.method(window.MusicCoreHost,'request',async(action,body)=>{
  if(action!=='core-media-prune')return request(action,body);
  assert.equal(body.connection_id,x.connection);
  for(const id of body.ids){removed.push(id);x.files.delete(id);}
  return {removed:body.ids};
 });
 const newer={...track,sha256:'e'.repeat(64)};
 x.setManifest({items:[newer],order:[asset],unavailable:[],pending_remote:[]});
 const refreshed=await api(path,'POST',{action:'refresh',id:linked.id});
 assert.deepEqual(refreshed.plans[0].trackIds,[newer.sha256]);
 assert.deepEqual(removed,[]);
 assert.equal(refreshed.used_bytes,800);
 assert.equal(refreshed.resume.available,true);
 const resumed=await api(path,'POST',{action:'resume',client_id:'fixture'});
 assert.equal(resumed.session.queue.length,2);
 assert.equal(resumed.session.current.track.metadata.title,'fixture');
 x.c.close();x.c.open();
 await api(path,'POST',{action:'forget-resume'});
 await api(path,'POST',{action:'auto-refresh'});
 assert.deepEqual(removed,[hash]);
 assert.ok(x.files.has(newer.sha256));
 assert.equal((await api(path)).used_bytes,400);
});
test('genre plans refresh the same genre and keep their completed originals on failure',async t=>{
 const x=await setup(),api=x.c.api,path='/player/offline';
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const source={genre:'Café Synth'};
 const manifest=item=>({items:[item],order:[item.id],unavailable:[],pending_remote:[]});
 const save=selection=>api(path,'POST',{action:'save',source:selection,name:'장르 · '+selection.genre});
 x.setManifest(manifest(track));
 const saved=(await save(source)).plans.find(plan=>plan.genre===source.genre);
 assert.ok(saved);
 assert.deepEqual((await save(source)).plans.filter(plan=>plan.genre===source.genre).map(plan=>plan.id),[saved.id]);
 assert.equal((await save({genre:'Electronic'})).plans.filter(plan=>plan.genre).length,2);
 await api(path,'POST',{action:'auto-setting',id:saved.id,mode:'online'});
 x.setManifest(Object.assign(Error('fixture storage unavailable'),{status:503}));
 await api(path,'POST',{action:'auto-refresh'});
 const current=async()=>(await api(path)).plans.find(plan=>plan.id===saved.id);
 const failed=await current();
 assert.equal(failed.autoRefresh.failed,true);
 assert.deepEqual(failed.trackIds,saved.trackIds);
 assert.equal((await api(path,'POST',{action:'play',id:saved.id,client_id:'fixture'})).session.current.asset_id,asset);
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,source);

 x.setManifest({items:[],order:[],unavailable:[],pending_remote:[]});
 await assert.rejects(api(path,'POST',{action:'refresh',id:saved.id}),/비어 있어/);
 assert.deepEqual((await current()).trackIds,saved.trackIds);
 const replacement={...track,id:'05050505-0505-4505-8505-050505050505',sha256:'e'.repeat(64)};
 x.setManifest(manifest(replacement));
 t.mock.method(Date,'now',()=>failed.autoRefresh.next+1);
 await api(path,'POST',{action:'auto-refresh'});
 const updated=await current();
 assert.equal(updated.genre,source.genre);
 assert.deepEqual(updated.coreAssetIds,[replacement.id]);
 assert.equal(updated.autoRefresh.failed,false);
 assert.ok(x.files.has(hash),'the active older queue must retain its original');
 assert.deepEqual(x.calls.filter(call=>call.path==='/offline/manifest').at(-1).body,source);
});
test('missing or mismatched current original never starts a detached queue',async()=>{
 const x=await setup();x.c.remember({...resource,sha256:'b'.repeat(64)});
 assert.equal(await x.c.detach(x.original,37,true),null);assert.equal(x.c.active,false);
 x.c.remember(resource);x.files.clear();assert.equal(await x.c.detach(x.original,37,true),null);
});
test('paused device remains paused when switching to saved original and returning online',async()=>{
 const x=await setup();await x.c.detach(x.original,37,false);
 const result=await x.c.reconnect(()=>37,()=>false);assert.ok(result);
 assert.deepEqual(x.calls.filter(c=>c.path.endsWith('/commands')).map(c=>c.body.action),['pause','seek']);
 assert.equal(result.claim.session.playback_id,x.original.playback_id);
 assert.equal(result.claim.session.desired_state,'paused');
 assert.equal(x.calls.find(c=>c.body?.action==='seek').body.position,37);assert.equal(x.c.active,false);
});
test('a missing server media ticket releases the attempted output and keeps the saved queue playing',async()=>{
 const x=await setup({remoteFailure:path=>path.endsWith('/output/ticket')?Object.assign(Error('missing original'),{status:404}):null});
 const local=await x.c.detach(x.original,37,true),path='/playback/sessions/'+local.session.id;
 assert.equal(await x.c.reconnect(()=>37,()=>false),null);
 assert.equal(x.c.active,true);
 const active=await x.c.api(path);
 assert.equal(active.desired_state,'playing');assert.equal(active.position,37);
 assert.deepEqual(active.queue.map(e=>e.id),['first','duplicate']);
 assert.match((await x.c.api(path+'/output/ticket','POST',{})).url,new RegExp(hash));
 assert.deepEqual(x.calls.filter(c=>c.body?.action==='release_output').map(c=>c.body.expected_version),[13]);
 await x.c.reconnect(()=>38,()=>false);
 assert.equal(x.calls.filter(c=>c.path.endsWith('/output/claim')).length,1);
});
test('an explicit server session read bypasses the saved queue and preserves it on a network failure',async()=>{
 let down=true;
 const x=await setup({remoteFailure:path=>down&&path==='/playback/sessions/core-session'?Object.assign(Error('disconnected'),{status:503}):null});
 const local=await x.c.detach(x.original,37,true);
 await assert.rejects(x.c.readCoreSession(null),{status:503});
 assert.equal((await x.c.api('/playback/current')).id,local.session.id);
 down=false;
 const fresh=await x.c.readCoreSession(null);
 assert.equal(fresh.id,x.original.id);assert.equal(x.c.active,true);
 assert.ok(x.calls.every(c=>!c.method),'reading the server must not claim or edit an output');
});
for(const status of [401,403])test(`a server ticket denied with ${status} still stops automatic saved continuation`,async()=>{
 const x=await setup({remoteFailure:path=>path.endsWith('/output/ticket')?Object.assign(Error('access revoked'),{status}):null});
 await x.c.detach(x.original,37,true);
 await assert.rejects(x.c.reconnect(()=>37,()=>false),{status});
 assert.equal(x.c.active,false);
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
test('a local pause while saving playback history wins over a confirmed server ticket',async t=>{
 const ticket=Promise.withResolvers(),ticketRequested=Promise.withResolvers();
 const enqueue=Promise.withResolvers(),enqueueStarted=Promise.withResolvers();
 const x=await setup({ticketDelay:()=>{ticketRequested.resolve();return ticket.promise;}});
 let now=1000;t.mock.method(performance,'now',()=>now);
 const write=PlayerStore.prototype.enqueue;
 t.mock.method(PlayerStore.prototype,'enqueue',async function(event){
  enqueueStarted.resolve();await enqueue.promise;return write.call(this,event);
 });
 const claim=await x.c.detach(x.original,37,true);
 const report=position=>x.c.api('/playback/sessions/'+claim.session.id+'/output/report','POST',{
  state:'playing',position,entry_id:claim.session.current_entry_id,playback_id:claim.session.playback_id,
  transport_revision:claim.session.transport_revision,sequence:position});
 await report(37);
 const pending=x.c.reconnect(()=>38,()=>false);
 await ticketRequested.promise;
 now+=1000;await report(38);
 await enqueueStarted.promise;
 ticket.resolve();await new Promise(resolve=>setImmediate(resolve));
 await localCommand(x.c,'pause');
 enqueue.resolve();
 assert.equal(await pending,null);
 assert.equal((await x.c.api('/playback/current')).desired_state,'paused');
 assert.equal(x.calls.filter(c=>c.body?.action==='release_output').length,1);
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
 x.c.cancelDetach();await x.c.api('/player/offline','POST',{action:'trim'});
 assert.ok(x.files.has(hash));
 await x.c.api('/player/offline','POST',{action:'forget-resume'});
 await x.c.api('/player/offline','POST',{action:'trim'});assert.ok(!x.files.has(hash));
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

test('Core keeps a verified pending save through reopening, rejects changed bytes, and skips finished originals',async t=>{
 const fixture=await setup(),{c,connection,files,remote}=fixture,path='/player/offline';
 const untouched=(await c.api(path)).plans;
 const item=(id,char)=>({...track,id,sha256:char.repeat(64),content_url:'/synthetic/'+id});
 const completed=item('new','b'),waiting=item('pending','c');
 const manifest=(last=waiting)=>fixture.setManifest({items:[track,completed,last],order:[asset,completed.id,completed.id,last.id],
  unavailable:[],pending_remote:[]});
 const original=window.MusicCoreHost.request,downloaded=[];
 let interrupt=true,corrupt=false;
 t.mock.method(window.MusicCoreHost,'request',async(action,body)=>{
  if(action==='core-media-ticket'&&body.sha256===completed.sha256&&corrupt){
   assert.equal(body.repairable,true);
   return {url:null};
  }
  if(action!=='core-media-download')return original(action,body);
  downloaded.push(body.spec.id);
  files.add(body.spec.sha256);
  if(body.spec.id===waiting.id&&interrupt)throw Error("Error invoking remote method 'music-core-connections': Error: 원본 다운로드 실패 (403).");
  return {bytes:body.spec.bytes,sha256:body.spec.sha256};
 });
 manifest();
 await assert.rejects(c.api(path,'POST',{action:'save',name:'New',source:{asset_ids:[asset,completed.id,completed.id,waiting.id]}}),{status:403,message:'로그인 정보와 보관 권한을 확인하세요.'});
 const failed=await c.api(path);
 assert.deepEqual(failed.plans,untouched);
 assert.equal(failed.pending_save.done,2);
 assert.equal(failed.pending_save.total,3);
 assert.equal(failed.pending_save.status,'auth_required');
 assert.equal(failed.download.error,failed.pending_save.error);
 assert.ok(files.has(completed.sha256));
 assert.equal(failed.trim_bytes,0);
 // The native writer can finish before IndexedDB receives its acknowledgment.
 await c.api(path,'POST',{action:'trim'});
 assert.ok(files.has(waiting.sha256));

 c.close();
 const reopened=new CoreContinuity(remote,connection,'fixture-credential');
 const id=failed.pending_save.id;
 const retry=()=>reopened.api(path,'POST',{action:'retry-save',id});
 assert.deepEqual((await reopened.api(path)).pending_save,failed.pending_save);
 const differentAccount=new CoreContinuity(remote,connection,'different-fixture-credential');
 assert.equal((await differentAccount.api(path)).pending_save,null);
 downloaded.length=0;
 manifest(item(waiting.id,'d'));
 await assert.rejects(retry(),/변경됐습니다/);
 assert.deepEqual(downloaded,[]);
 assert.deepEqual((await reopened.api(path)).plans,untouched);
 assert.equal((await reopened.api(path)).pending_save.status,'partial');
 manifest();
 interrupt=false;corrupt=true;
 const done=await retry();
 assert.deepEqual(downloaded,[completed.id,waiting.id]);
 assert.equal(done.pending_save,null);
 assert.deepEqual(done.plans.find(plan=>plan.name==='New').coreAssetIds,[asset,completed.id,completed.id,waiting.id]);
 assert.ok(files.has(hash)&&files.has(completed.sha256)&&files.has(waiting.sha256));
 await assert.rejects(reopened.api(path,'POST',{action:'remove',id:untouched[0].id,expected_updated:untouched[0].updated-1}),/다시 확인/);
 assert.equal((await reopened.api(path)).plans.length,2);
});

test('retention uses physical Core ownership across different asset IDs for the same bytes',async()=>{
 const x=await setup(),api=x.c.api,path='/player/offline',alias={...track,id:'22222222-2222-4222-8222-222222222222'};
 const first=(await api(path)).plans[0];
 x.setManifest({items:[alias],order:[alias.id],unavailable:[],pending_remote:[]});
 await api(path,'POST',{action:'save',name:'Alias',source:{asset_ids:[alias.id]}});
 const reasons=()=>api(path,'POST',{action:'track-retention',asset_id:asset,plan_id:first.id});
 const before=await reasons();
 assert.equal(before.truncated,false);
 assert.deepEqual(before.files[0].owners.map(owner=>owner.name).sort(),['Alias','saved']);
 assert.deepEqual(new Set(before.files[0].reasons),new Set(['published_plan','shared_plans']));
 assert.equal(before.files[0].stored_bytes,400);
 assert.equal(before.files[0].state,'complete');
 await x.c.detach(x.original,37,true);
 const {files:[playing]}=await reasons();
 assert.ok(playing.reasons.includes('current_queue'));
 assert.ok(playing.reasons.includes('saved_queue'));
 await assert.rejects(api(path,'POST',{action:'track-retention',asset_id:alias.id,plan_id:first.id}),{status:404});
 const serialized=JSON.stringify(playing);
 assert.ok(!serialized.includes(hash)&&!serialized.includes('content_url'));
});

test('Core manifest authentication blocks before a download and explicit retry clears the old status while loading',async()=>{
 const path='/player/offline';
 const fixture=await setup(),{connection,remote,c}=fixture;
 const published=(await c.api(path)).plans;
 c.close();
 let deny=true,resolveLookup,beginLookup;
 const lookup=new Promise(resolve=>{beginLookup=resolve;});
 const waiting=new Promise(resolve=>{resolveLookup=resolve;});
 const transport=async(endpoint,method,body)=>{
  if(endpoint==='/offline/manifest'){
   if(deny)throw Object.assign(Error('private fixture denial'),{status:401});
   beginLookup();
   await waiting;
  }
  return remote(endpoint,method,body);
 };
 const reopened=new CoreContinuity(transport,connection,'fixture-credential');
 await assert.rejects(reopened.api(path,'POST',{action:'save',name:'new',source:{asset_ids:[asset]}}),
  {status:401,message:'로그인 정보와 보관 권한을 확인하세요.'});
 const failed=await reopened.api(path);
 assert.deepEqual(failed.plans,published);
 assert.equal(failed.pending_save.status,'auth_required');
 assert.equal(failed.pending_save.done,0);
 assert.doesNotMatch(JSON.stringify(failed),/private fixture denial/);
 deny=false;
 const resubmitted=reopened.api(path,'POST',{action:'retry-save',id:failed.pending_save.id});
 try{
  await Promise.race([lookup,resubmitted.then(()=>assert.fail('retry finished before lookup'))]);
  const during=await reopened.api(path);
  assert.equal(during.pending_save.status,'pending');
  assert.equal(during.pending_save.error,null);
  assert.equal(during.pending_save.id,failed.pending_save.id);
  assert.deepEqual(during.plans,published);
 }finally{resolveLookup();}
 const saved=await resubmitted;
 assert.equal(saved.pending_save,null);
 assert.ok(saved.plans.some(plan=>plan.name==='new'));
 assert.ok(saved.plans.some(plan=>plan.id===published[0].id));
});


test('legacy media auth matches only native download messages and the known Electron bridge',()=>{
 assert.equal(offlineDownloadStatus(Error('원본 다운로드 실패 (401).')),401);
 assert.equal(offlineDownloadStatus(Error("Error invoking remote method 'music-core-connections': Error: 원본 다운로드 실패 (403).")),403);
 assert.equal(offlineDownloadStatus(Error('arbitrary prefix: 원본 다운로드 실패 (401).')),0);
 assert.equal(offlineDownloadStatus(Error('upstream mentioned an incidental HTTP 401')),0);
 assert.equal(offlineDownloadStatus(Object.assign(Error('원본 다운로드 실패 (401).'),{status:503})),503);
});

test('automatic return pins one cursor and confirms the ticket before restoring play',async()=>{
 const x=await setup();await x.c.detach(x.original,37,true);
 let cursor=37;
 const result=await x.c.reconnect(()=>++cursor,()=>false);
 assert.ok(result);
 assert.equal(result.claim.session.desired_state,'playing');
 assert.equal(result.claim.session.playback_id,x.original.playback_id);
 const actions=x.calls.filter(c=>c.path.endsWith('/commands')||c.path.endsWith('/output/ticket'));
 assert.deepEqual(actions.map(c=>c.body.action??'ticket'),['pause','seek','ticket','play']);
 assert.equal(actions[1].body.position,38);
 assert.equal(actions[2].body.start,38);
});

test('sleep arriving during the play acknowledgement parks the claimed output',async()=>{
 let blocked=false;
 const x=await setup({remoteFailure:(_path,_method,body)=>{
   if(body?.action==='play')blocked=true;
 }});
 await x.c.detach(x.original,37,true);
 const result=await x.c.reconnect(()=>37,()=>blocked);
 assert.equal(result.claim.session.desired_state,'paused');
 assert.deepEqual(x.calls.flatMap(c=>c.body?.action?[c.body.action]:[]),['pause','seek','play','pause']);
});
