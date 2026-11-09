import 'fake-indexeddb/auto';
import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/api/musicProvider';export * from './src/api/directApi';export * from './src/api/playerStore';export * from './src/playback/localQueue'",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {SubsonicProvider,createDirectApi,PlayerStore,LocalQueue}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].contents).toString('base64'));

test('direct album properties use actual song path and normalize server bitrate',async()=>{
 const song={id:'song',title:'Track',albumId:'album',album:'Album',path:'music/album/track.flac',size:12345,bitRate:900,samplingRate:96000,bitDepth:24,channelCount:2};
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,p)=>{
  if(endpoint==='getSong'){if(p.id!=='song')throw Error('Not a song');return {data:{song},total:null};}
  if(endpoint==='getAlbum')return {data:{album:{id:'album',name:'Album',song:[song],songCount:1,duration:10}},total:null};
  return {data:{},total:null};
 });
 const api=createDirectApi(provider);
 const value=await api('/assets/cover-id/properties?album=true&release_id=album');
 assert.equal(value.asset_id,'song');assert.equal(value.path,'music/album/track.flac');assert.equal(value.metadata.bitrate,900000);assert.equal(value.metadata.channels,2);assert.equal(value.size_bytes,12345);
 const location=await api('/assets/song/file-location');assert.equal(location.asset_id,'song');assert.equal(location.relative_path,value.path);
});

test('album table sorts the complete result and keeps native first pages bounded',async()=>{
 const rows=Array.from({length:503},(_,i)=>({id:String(i),name:String(i).padStart(4,'0'),songCount:i+1,playCount:i%9,duration:i*60,userRating:0}));
 const calls=[];const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,p)=>{calls.push({...p});return {data:{albumList2:{album:rows.slice(p.offset,p.offset+p.size)}},total:rows.length};});
 const native=await provider.albums(new URLSearchParams({sort:'title',descending:'false',limit:'20'}));assert.equal(native.items.length,20);assert.equal(calls.length,1);assert.equal(calls[0].size,20);
 const reverse=await provider.albums(new URLSearchParams({sort:'count',descending:'true',limit:'1',offset:'1'}));assert.equal(reverse.total,503);assert.equal(reverse.items[0].id,'501');
 await provider.store.set('album-preferences',{'0':{version:1,rating:4.5,favorite:true}});
 const rated=await provider.albums(new URLSearchParams({sort:'rating',descending:'true',limit:'1'}));assert.equal(rated.items[0].id,'0');assert.equal(rated.items[0].rating,4.5);
});

test('remote album lists retain provided disc summaries and leave missing metadata unknown',async()=>{
 const calls=[];
 const rows=[{id:'multi',name:'Album',songCount:3,discs:[{number:2,label:'CD 2',count:1,cover_id:'two'},{number:1,label:'CD 1',count:2,cover_id:'one'}]},
  {id:'other',name:'Album',songCount:8},{id:'sole-two',name:'Separate edition',songCount:1,discs:[{number:2,count:1,cover_id:'solo'}]}];
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,p)=>{calls.push({endpoint,p});return {data:{albumList2:{album:rows}},total:rows.length};});
 const page=await provider.albums(new URLSearchParams({sort:'title',limit:'3'}));
 assert.equal(page.items[0].disc_count,2);assert.deepEqual(page.items[0].discs.map(d=>d.number),[1,2]);
 assert.equal(page.items[1].discs,undefined);assert.equal(page.items[2].disc_count,undefined);
 assert.deepEqual(calls.map(c=>c.endpoint),['getAlbumList2']);
 assert.equal(page.items.length,3); // Identical album titles preserve provider identities.
});

test('standalone local albums request one disc summary batch for only the final page',async()=>{
 const calls=[],rows=[{id:'a',name:'A',songCount:3},{id:'b',name:'B',songCount:2}];
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,p)=>{
  calls.push({endpoint,p});
  if(endpoint==='getAlbumDiscSummaries')return {data:{albumDiscSummaries:{b:{disc_count:2,discs:[{number:1,label:'CD 1',count:1,cover_id:'b1'},{number:2,label:'CD 2',count:1,cover_id:'b2'}]}}},total:null};
  return {data:{albumList2:{album:rows}},total:rows.length};
 },'files');
 const page=await provider.albums(new URLSearchParams({sort:'count',descending:'false',limit:'1'}));
 assert.equal(page.items[0].id,'b');assert.equal(page.items[0].disc_count,2);
 assert.deepEqual(calls.map(c=>c.endpoint),['getAlbumList2','getAlbumDiscSummaries']);
 assert.deepEqual(calls[1].p.ids,['b']);
});

test('album preferences preserve half stars locally and use albumId for likes',async()=>{
 const calls=[];const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,p)=>{calls.push({endpoint,p});return {data:endpoint==='getAlbum'?{album:{id:'a',name:'Album'}}:{},total:null};});
 const api=createDirectApi(provider),path='/browse/albums/a/preferences';
 assert.equal((await api(path)).version,0);
 const result=await api(path,'PATCH',{expected_version:0,favorite:true,rating:2.5});assert.equal(result.rating,2.5);
 await new Promise(r=>setTimeout(r,30));assert.ok(calls.some(c=>c.endpoint==='star'&&c.p.albumId==='a'));assert.ok(!calls.some(c=>c.endpoint==='setRating'));
 await assert.rejects(()=>api(path,'PATCH',{expected_version:0,rating:1}),/변경/);
});

test('shuffle remains effective when replacing the queue and manual moves disable it',()=>{
 const q=new LocalQueue('shuffle-regression');
 const tracks=Array.from({length:20},(_,i)=>({id:String(i),library_id:'test',metadata:{title:String(i)},available:true}));
 q.command('replace',{start_index:19},tracks);
 const playing=q.state.current_entry_id,playback=q.state.playback_id;
 q.command('shuffle',{shuffled:true});
 assert.equal(q.state.queue[0].id,playing);assert.equal(q.state.playback_id,playback);
 assert.equal(new Set(q.state.queue.map(e=>e.asset_id)).size,20);
 q.command('replace',{start_index:19},tracks);
 assert.equal(q.state.queue[0].asset_id,'19');assert.equal(q.state.shuffled,true);
 q.command('move',{entry_id:q.state.queue[2].id,before_entry_id:q.state.queue[0].id});
 assert.equal(q.state.shuffled,false);
});

test('a selected song can start a complete queue beyond the visible page',()=>{
 const q=new LocalQueue('page-scope');
 const tracks=Array.from({length:120},(_,i)=>({id:String(i),library_id:'test',metadata:{title:String(i)},available:true}));
 q.command('shuffle',{shuffled:true});
 q.command('replace',{start_asset_id:'119'},tracks);
 assert.equal(q.state.queue_count,120);assert.equal(q.state.queue[0].asset_id,'119');assert.equal(q.state.shuffled,true);
 const before=q.state;
 assert.throws(()=>q.command('replace',{start_asset_id:'outside'},tracks));assert.equal(q.state,before);
});
globalThis.window=new EventTarget();

test('new direct sources retain media identity and device preferences without unsupported server writes',async()=>{
 const calls=[],spec={path:'/Audio/song/stream',query:{static:true}};
 const song={id:'song',title:'Track',albumId:'album',album:'Album',provider_media:spec};
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{calls.push(endpoint);
  if(endpoint==='getSong')return {data:{song},total:null};
  if(endpoint==='getAlbum')return {data:{album:{id:'album',name:'Album',song:[song]}},total:null};
  if(endpoint==='getPlaylists')return {data:{playlists:{playlist:[]}},total:0};
  throw Error('Unsupported remote operation: '+endpoint);
 },'jellyfin');
 const api=createDirectApi(provider);
 const track=await provider.track('song');assert.deepEqual(track.metadata.provider_media,spec);
 const saved=await api('/assets/song/preferences','PATCH',{expected_version:1,favorite:true,rating:3.5});
 assert.equal(saved.rating,3.5);assert.equal((await provider.store.scoped('outbox')).length,0);
 const list=await api('/playlists','POST',{name:'Device playlist',kind:'STATIC',entries:['song']});
 assert.ok(list.id.startsWith('player:'));assert.equal((await api('/playlists/'+encodeURIComponent(list.id)+'/items')).items.length,1);
 assert.ok(!calls.includes('createPlaylist')&&!calls.includes('setRating')&&!calls.includes('star'));
 const ticket=await api('/assets/song/playback-ticket','POST');const url=new URL(ticket.url,'https://player.invalid');
 assert.equal(url.pathname,'/source-media');assert.deepEqual(JSON.parse(url.searchParams.get('spec')),spec);
 const restored=new SubsonicProvider(provider.id,async()=>{throw Error('offline');},'jellyfin');
 assert.equal((await restored.track('song')).metadata.rating,3.5);
 assert.equal(restored.capabilities.transcoding,false);
});

test('new source first page never starts a complete cloud catalog scan',async()=>{
 const calls=[];const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params)=>{calls.push({endpoint,params});return {data:{searchResult3:{song:[{id:'file',title:'file',provider_media:{path:'/content'}}]}},total:1};},'onedrive');
 const page=await provider.tracks({limit:20});await new Promise(r=>setTimeout(r,20));
 assert.equal(page.items.length,1);assert.equal(calls.length,1);assert.equal(calls[0].params.songCount,20);
});
Object.defineProperty(globalThis,'navigator',{value:{storage:{persist:async()=>true}},configurable:true});
const songs=['a','b'].map(id=>({id,title:id,albumId:'album',album:'Test',artistId:'artist',artist:'Artist',suffix:'flac',bitRate:1000,duration:100,track:1}));
function mock(){let online=true;const calls=[];return {calls,set online(value){online=value;},request:async(endpoint,params={})=>{
  calls.push({endpoint,params});if(!online)throw Error('Network unavailable');
  const values={getScanStatus:{scanStatus:{count:2}},getSong:{song:songs.find(s=>s.id===params.id)},getAlbum:{album:{song:songs}},search3:{searchResult3:{song:songs}}};
  return {data:values[endpoint]||{},total:null};
}};}
test('local queue snapshots stay immutable and restore paused without Core',async()=>{
  const remote=mock(),id=crypto.randomUUID();const provider=new SubsonicProvider(id,remote.request),api=createDirectApi(provider);
  const initial=await api('/playback/current');const result=await api(`/playback/sessions/${id}/commands`,'POST',{command_id:'replace',expected_version:initial.version,action:'replace',source:{asset_ids:['a','b']}});
  assert.equal(initial.queue.length,0);assert.equal(result.session.queue.length,2);
  assert.deepEqual(await api(`/playback/sessions/${id}/commands`,'POST',{command_id:'replace',action:'replace'}),{...result,duplicate:true});
  const restarted=createDirectApi(new SubsonicProvider(id,remote.request)),state=await restarted('/playback/current');
  assert.equal(state.desired_state,'paused');assert.equal(state.output.connected,false);assert.equal(state.current.asset_id,'a');assert.equal(state.queue.length,2);
  const pref=await api('/assets/a/preferences');await api('/assets/a/preferences','PATCH',{expected_version:pref.version,rating:3.5});
  assert.equal(remote.calls.filter(c=>c.endpoint==='setRating').length,0);
  assert.equal((await restarted('/assets/a/preferences')).rating,3.5);
  const live=await api('/playback/current');
  const cleared=await api(`/playback/sessions/${id}/commands`,'POST',{command_id:'clear',expected_version:live.version,action:'clear'});
  const duplicate=await api(`/playback/sessions/${id}/commands`,'POST',{command_id:'replace',action:'replace'});
  assert.equal(duplicate.duplicate,true);assert.deepEqual(duplicate.session,cleared.session);assert.equal(duplicate.session.queue.length,0);
});
test('ended advances while disconnected; queued scrobble retries retain one timestamp',async()=>{
  const remote=mock(),id=crypto.randomUUID(),provider=new SubsonicProvider(id,remote.request),api=createDirectApi(provider);
  const initial=await api('/playback/current'),s=(await api(`/playback/sessions/${id}/commands`,'POST',{command_id:'replace',expected_version:initial.version,action:'replace',source:{asset_ids:['a','b']}})).session;
  remote.online=false;
  const next=await api(`/playback/sessions/${id}/output/report`,'POST',{state:'ended',entry_id:s.current_entry_id,transport_revision:s.transport_revision,position:100});
  assert.equal(next.session.current.asset_id,'b');assert.equal((await provider.store.scoped('outbox')).length,1);
  const timestamp=(await provider.store.scoped('outbox'))[0].params.time;
  // Explicit sync waits for delivery, and repeated sync leaves no second event.
  await new Promise(r=>setTimeout(r,20));remote.online=true;
  await api('/player/offline','POST',{action:'sync'});await api('/player/offline','POST',{action:'sync'});
  assert.equal((await provider.store.scoped('outbox')).length,0);
  assert.deepEqual(remote.calls.filter(c=>c.endpoint==='scrobble').map(c=>c.params.time),[timestamp,timestamp]);
});

test('independent smart lists and tags evaluate nested rules and survive refresh and account changes',async()=>{
 const remote=mock(),id=crypto.randomUUID(),p=new SubsonicProvider(id,remote.request),api=createDirectApi(p);
 await p.catalogIndex();await api('/assets/a/user-tags','PUT',{expected_version:0,values:{mood:['calm']}});
 await api('/assets/a/preferences','PATCH',{expected_version:1,rating:3.5,favorite:true});
 const rule={kind:'all',children:[{kind:'condition',field:'rating',op:'gte',value:3.5},{kind:'any',children:[{kind:'condition',field:'user.mood',op:'eq',value:'calm'},{kind:'condition',field:'title',op:'eq',value:'never'}]}]};
 const list=await api('/playlists','POST',{kind:'SMART',name:'Local smart',rule,limit:100,sort_by:'title'});
 assert.match(list.id,/^player:/);assert.deepEqual((await api('/playlists/'+encodeURIComponent(list.id)+'/items')).items.map(t=>t.id),['a']);
 const reloaded=new SubsonicProvider(id,remote.request),second=createDirectApi(reloaded);assert.equal((await reloaded.track('a')).metadata.rating,3.5);assert.equal((await reloaded.track('a')).metadata.favorite,true);assert.equal((await second('/playlists')).at(-1).id,list.id);
 const other=createDirectApi(new SubsonicProvider(crypto.randomUUID(),remote.request));assert.equal((await other('/playlists')).length,0);
 const frequent=await p.tracks({sort_by:'title',rule:{kind:'condition',field:'total_play_count',op:'gt',value:0}});assert.equal(frequent.total,0);
});
test('downloaded original survives a fresh provider and plays without any server request',async()=>{
  const remote=mock(),id=crypto.randomUUID(),provider=new SubsonicProvider(id,remote.request),api=createDirectApi(provider);
  await api('/status');
  const originalFetch=globalThis.fetch,bytes=new Uint8Array([1,2,3,4,5]);
  globalThis.fetch=async url=>{assert.match(String(url),/^\/subsonic-stream\?id=.+&download=1$/);return new Response(bytes,{headers:{'Content-Type':'audio/flac'}});};
  try{await api('/player/offline','POST',{action:'save',name:'Test',source:{asset_ids:['a']}});}finally{globalThis.fetch=originalFetch;}
  const offline=await api('/player/offline');assert.equal(offline.plans.length,1);assert.equal(offline.used_bytes,5);
  remote.online=false;const restored=createDirectApi(new SubsonicProvider(id,remote.request));assert.equal((await restored('/status')).file_count,2);
  const s=await restored('/playback/current');const current=(await restored(`/playback/sessions/${id}/commands`,'POST',{command_id:'offline',expected_version:s.version,action:'replace',source:{asset_ids:offline.plans[0].trackIds}})).session;
  const ticket=await restored(`/playback/sessions/${id}/output/ticket`,'POST',{context:{network:'metered'},start:0});
  assert.match(ticket.url,/^blob:/);assert.equal(ticket.stream.profile,null);assert.equal(current.current.asset_id,'a');
  assert.deepEqual(new Uint8Array(await (await fetch(ticket.url)).arrayBuffer()),bytes);
});
test('a successful older write cannot erase a newer edit in the same outbox slot',async()=>{
  const store=new PlayerStore(crypto.randomUUID());await store.enqueue({id:'favorite:a',endpoint:'star',params:{id:'a'},created:1});
  let release,started;const start=new Promise(r=>started=r),wait=new Promise(r=>release=r);
  const flushing=store.flush(async()=>{started();await wait;});await start;
  await store.enqueue({id:'favorite:a',endpoint:'unstar',params:{id:'a'},created:2});release();await flushing;
  assert.equal((await store.scoped('outbox'))[0].endpoint,'unstar');
});


test('indexed sorting pages only requested rows, retains service counts and makes no list HTTP requests',async()=>{
  const values=Array.from({length:1040},(_,n)=>({...songs[0],id:String(n),title:String(1040-n).padStart(4,'0'),playCount:n%11}));
  const calls=[];const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params={})=>{calls.push({endpoint,params});return {data:{searchResult3:{song:values.slice(params.songOffset||0,(params.songOffset||0)+(params.songCount||100))}},total:1040};});
  await provider.catalogIndex();assert.equal(calls.length,3);calls.length=0;
  const page=await provider.tracks({offset:100,limit:100,sort_by:'title'});assert.equal(page.total,1040);assert.equal(page.items.length,100);assert.equal(page.items[0].metadata.title,'0101');assert.equal(calls.length,0);
  const frequent=await provider.tracks({limit:100,sort_by:'total_play_count',descending:true,rule:{kind:'condition',field:'total_play_count',op:'gt',value:0}});
  assert.equal(frequent.total,945);assert.equal(frequent.items[0].metadata.total_play_count,10);assert.equal(calls.length,0);
});

test('first default page does not wait for full catalog indexing',async()=>{
  let release,started;const gate=new Promise(r=>release=r),waiting=new Promise(r=>started=r);
  const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params)=>{if(params.songOffset===500){started();await gate;return {data:{searchResult3:{song:[]}},total:500};}
    return {data:{searchResult3:{song:Array.from({length:params.songCount},(_,n)=>({...songs[0],id:String(n)}))}},total:500};});
  const first=await provider.tracks({limit:100,sort_by:'title'});assert.equal(first.items.length,100);assert.equal(first.total,500);
  await waiting;release();await provider.catalogIndex();
});

test('artist facts and tag identity survive unavailable external info',async()=>{
 for(const kind of ['subsonic','files']){
  const calls=[],provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{
   calls.push(endpoint);
   if(endpoint==='getArtistInfo2')throw Error('not supported');
   return {data:{artist:{musicBrainzId:'11111111-1111-4111-8111-111111111111',album:[{artist:'Artist',coverArt:'cover',songCount:4,duration:120,year:2020,genre:'Rock'}]}},total:null};
  },kind);
  const detail=await createDirectApi(provider)('/browse/artists/artist');
  assert.equal(detail.name,'Artist');assert.equal(detail.tracks,4);assert.equal(detail.cover_id,'cover');
  assert.equal(detail.musicbrainz_id,'11111111-1111-4111-8111-111111111111');assert.equal(detail.info.links[0].label,'MusicBrainz');
  assert.equal(calls.includes('getArtistInfo2'),kind==='subsonic');
 }
});

test('direct offline cleanup waits for a download plan and counts duplicate audio only once',async t=>{
 const remote=mock(),provider=new SubsonicProvider(crypto.randomUUID(),remote.request),api=createDirectApi(provider);
 const path='/player/offline';
 let finishDownload,notifyDownload;
 const downloading=new Promise(resolve=>{notifyDownload=resolve;});
 const downloadGate=new Promise(resolve=>{finishDownload=resolve;});
 const originalTrim=provider.store.trim.bind(provider.store),planCounts=[];
 t.mock.method(provider.store,'trim',async()=>{
  planCounts.push((await provider.store.plans()).length);
  return originalTrim();
 });
 t.mock.method(globalThis,'fetch',async url=>{
  if(new URL(url,'https://player.invalid').searchParams.get('id')==='b'){notifyDownload();await downloadGate;}
  return new Response(new Uint8Array([1,2,3,4,5]));
 });
 const saving=api(path,'POST',{action:'save',name:'duplicates',source:{asset_ids:['a','a','b']}});
 await downloading;
 const trimming=api(path,'POST',{action:'trim'});
 try {
  const progress=(await api(path)).download;
  assert.equal(progress.done,2);
 } finally {finishDownload();}
 await saving;await trimming;
 const final=await api(path);
 assert.deepEqual(planCounts,[1]);
 assert.deepEqual(final.plans[0].trackIds,['a','a','b']);
 assert.equal(final.plans[0].bytes,10);
 assert.equal(final.used_bytes,10);
 assert.ok(await provider.store.media('a'));
});

test('a direct download failure preserves completed plans and reports partial progress',async t=>{
 const remote=mock(),provider=new SubsonicProvider(crypto.randomUUID(),remote.request),api=createDirectApi(provider);
 const path='/player/offline',bytes=new Uint8Array([1,2,3]);
 t.mock.method(globalThis,'fetch',async url=>new URL(url,'https://player.invalid').searchParams.get('id')==='b'
  ?new Response('',{status:503}):new Response(bytes));
 const before=await api(path,'POST',{action:'save',id:'plan',name:'previous',source:{asset_ids:['a']}});
 await assert.rejects(api(path,'POST',{action:'save',id:'plan',name:'replacement',source:{asset_ids:['a','b']}}),/503/);
 const failed=await api(path);
 assert.deepEqual(failed.plans,before.plans);
 assert.deepEqual(failed.download,{name:'replacement',total:2,done:1,error:'원본 다운로드 실패 (503).'});
 assert.ok(await provider.store.media('a'));
 await api(path,'POST',{action:'trim'});
 assert.equal((await api(path)).used_bytes,3);
});
