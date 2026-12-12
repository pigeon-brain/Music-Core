import 'fake-indexeddb/auto';
import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const webLocks=navigator.locks;
const bundle=await build({stdin:{contents:"export * from './src/api/musicProvider';export * from './src/api/directApi';export * from './src/api/playerStore';export * from './src/playback/localQueue';export * from './src/connectionBridge';export * from './src/playback/offlineAutoRefresh';export * from './src/directConnectionMonitor';export * from './src/trackArtistCredits'",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {SubsonicProvider,createDirectApi,PlayerStore,LocalQueue,connectionRequest,startOfflineAutoRefresh,startDirectConnectionMonitor,
 songTrack,trackArtistCredits,artistBadge}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].contents).toString('base64'));

const retryPendingSave=async(api,path)=>api(path,'POST',{action:'retry-save',id:(await api(path)).pending_save.id});
const discardPendingSave=async(api,path)=>api(path,'POST',{action:'discard-save',id:(await api(path)).pending_save.id});

test('direct song credits retain contributor roles, homonym IDs and positional gaps',async()=>{
 const mbids=['11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'];
 const song={id:'song',title:'Track',albumId:'album',album:'Album',artists:[
  {id:'unlabelled',name:''},{id:'first',name:'Same name',musicBrainzId:mbids[0]},{id:'second',name:'Same name',musicBrainzId:mbids[1]},
 ],albumArtists:[{id:'album-artist',name:'Album artist'}],displayComposer:'Written as display text',
 contributors:[{role:'lyricist',artist:{id:'writer',name:'Writer'}},{role:'conductor',artist:{id:'second',name:'Same name'}},
  {role:'composer',artist:{id:'composer',name:'Composer'}},null]};
 const credits=trackArtistCredits(songTrack(song).metadata);
 assert.deepEqual(credits.map(({id,role})=>[id,role]),[
  ['first','primary'],['second','primary'],['album-artist','album'],['writer','lyricist'],['second','conductor'],['composer','composer'],
 ]);
 assert.equal(artistBadge(credits[1],credits),`MusicBrainz · ${mbids[1]}`);
 assert.equal(credits[4].musicbrainz_id,mbids[1]);
 const legacy=trackArtistCredits({artist:['','Same name'],artist_ids:['wrong','second'],lyricist:'Writer'});
 assert.deepEqual(legacy,[{name:'Same name',id:'second',role:'primary'},{name:'Writer',role:'lyricist'}]);
 assert.deepEqual(trackArtistCredits({artist_credits:[],artist:'old tag'}),[]);
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{
  if(endpoint==='getArtist')return {data:{artist:{album:[{id:'album'}]}},total:null};
  if(endpoint==='getAlbum')return {data:{album:{song:[song,{...song,id:'other',contributors:[]}]}},total:null};
  throw Error(endpoint);
 });
 assert.deepEqual((await provider.tracks({artist_id:'writer'})).items.map(track=>track.id),['song']);
});

test('desktop artist roles scope browse and playback and retain local history sorting',async()=>{
 const artist={id:'writer',name:'Writer'};
 const song=(id,title,role)=>({id,title,albumId:id,album:title,artists:[{id:'soloist',name:'Soloist'}],contributors:[{role,artist}]});
 const songs=[song('a','Alpha','lyricist'),song('b','Beta','lyricist'),song('c','Gamma','conductor')];
 const albums=songs.map(value=>({id:value.albumId,name:value.album,songCount:1}));
 const calls=[];
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params)=>{
  calls.push({endpoint,params});
  if(endpoint==='getScanStatus')return {data:{scanStatus:{count:3,revision:'one'}},total:null};
  if(endpoint==='getArtist')return {data:{artist:{...artist,roles:{lyricist:2,conductor:1},
   album:params.role==='conductor'?[albums[2]]:albums,songCount:3}},total:null};
  if(endpoint==='getAlbumDiscSummaries')return {data:{albumDiscSummaries:{}},total:null};
  if(endpoint==='search3')return {data:{searchResult3:{song:songs}},total:3};
  if(endpoint==='getArtistSongs'){
   const selected=songs.filter(value=>value.contributors[0].role===params.role);
   return {data:{songs:selected.slice(params.offset,params.offset+params.count)},total:selected.length};
  }
  throw Error(endpoint);
 },'files');
 const api=createDirectApi(provider);
 assert.equal((await provider.status()).capabilities.artist_role_filter,true);
 assert.equal((await provider.status()).capabilities.artist_album_role_filter,true);
 assert.deepEqual((await api('/browse/artists/writer')).roles,{lyricist:2,conductor:1});
 const albumPage=await api('/browse/albums?artist_id=writer&artist_role=conductor');
 assert.deepEqual(albumPage.items.map(item=>item.id),['c']);
 const scope={artist_id:'writer',artist_role:'lyricist'};
 const page=await api('/catalog/query','POST',{...scope,offset:1,limit:1});
 assert.equal(page.total,2);
 assert.deepEqual(page.items.map(item=>item.id),['b']);
 assert.deepEqual(calls.at(-1),{endpoint:'getArtistSongs',params:{id:'writer',role:'lyricist',query:undefined,sort:undefined,descending:undefined,offset:1,count:1}});

 await provider.store.set('history:b',{count:9});
 await provider.store.set('history:c',{count:12});
 const byHistory=await api('/catalog/query','POST',{...scope,sort_by:'total_play_count',descending:true});
 assert.deepEqual(byHistory.items.map(item=>item.id),['b','a']);
 const search=await api('/catalog/query','POST',{...scope,query:'Ｂｅｔａ',sort_by:'total_play_count',descending:true});
 assert.deepEqual(search.items.map(item=>item.id),['b']);

 const initial=await api('/playback/current');
 const {session}=await api('/playback/sessions/'+initial.id+'/commands','POST',{
  command_id:'role-queue',expected_version:initial.version,action:'replace',source:{catalog_query:scope},
 });
 assert.deepEqual(session.queue.map(entry=>entry.asset_id),['a','b']);
 assert.equal(calls.some(call=>call.endpoint==='getAlbum'),false);
});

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

test('direct playback preserves the album origin for one occurrence and reopens the same mixed queue',async()=>{
 const id=crypto.randomUUID();
 const song={id:'same-song',title:'Synthetic',albumId:'album',replayGain:{trackGain:-9,albumGain:-3}};
 const request=async(endpoint)=>{
  if(endpoint==='getAlbum')return {data:{album:{song:[song]}},total:1};
  assert.equal(endpoint,'getPlaylist');
  return {data:{playlist:{name:'Synthetic',entry:[song]}},total:1};
 };
 const api=createDirectApi(new SubsonicProvider(id,request));
 const path=`/playback/sessions/${id}/commands`;
 const initial=await api('/playback/current');
 const replaced=await api(path,'POST',{command_id:'album',expected_version:initial.version,
  action:'replace',source:{collection:{kind:'album',id:'album',expected_revision:'direct'}}});
 const {session}=await api(path,'POST',{command_id:'playlist',expected_version:replaced.session.version,
  action:'append',source:{playlist_id:'list'}});
 const restored=await createDirectApi(new SubsonicProvider(id,request))('/playback/current');
 assert.deepEqual(restored.queue,session.queue);
 assert.equal(restored.current.origin.kind,'album');
 assert.equal(restored.queue[1].origin.kind,'local');
 assert.equal(restored.queue[1].asset_id,restored.current.asset_id);
 assert.notEqual(restored.queue[1].id,restored.current.id);
});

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
  globalThis.fetch=async url=>{assert.match(String(url),/^\/subsonic-stream\?id=.+&download=1&format=raw$/);return new Response(bytes,{headers:{'Content-Type':'audio/flac'}});};
  try{await api('/player/offline','POST',{action:'save',name:'Test',source:{asset_ids:['a']}});}finally{globalThis.fetch=originalFetch;}
  const offline=await api('/player/offline');assert.equal(offline.plans.length,1);assert.equal(offline.used_bytes,5);
  remote.online=false;const restored=createDirectApi(new SubsonicProvider(id,remote.request));assert.equal((await restored('/status')).file_count,2);
  const s=await restored('/playback/current');remote.calls.length=0;
  const current=(await restored(`/playback/sessions/${id}/commands`,'POST',{command_id:'offline',expected_version:s.version,action:'replace',source:{offline_plan_id:offline.plans[0].id}})).session;
  const ticket=await restored(`/playback/sessions/${id}/output/ticket`,'POST',{context:{network:'metered'},start:0});
  assert.deepEqual(remote.calls,[]);
  const otherId=crypto.randomUUID(),other=createDirectApi(new SubsonicProvider(otherId,remote.request));
  const otherState=await other('/playback/current');
  await assert.rejects(other(`/playback/sessions/${otherId}/commands`,'POST',{
    command_id:'cross-scope',expected_version:otherState.version,action:'replace',source:{offline_plan_id:offline.plans[0].id}
  }),/보관 목록/);
  assert.equal((await other('/playback/current')).queue.length,0);
  assert.deepEqual(remote.calls,[]);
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

test('direct artist lists pass through separate tag identities for the same spelling',async()=>{
 const ids=['11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'];
 const artists=ids.map((musicBrainzId,i)=>({id:'artist-'+i,name:'Same name',musicBrainzId}));
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params,signal)=>{
  assert.equal(endpoint,'getArtistPage');
  assert.deepEqual(params,{query:'Same name',offset:1,count:1});
  assert.equal(signal,abort.signal);
  return {data:{artists:artists.slice(1).map(artist=>({...artist,homonym:true}))},total:2};
 },'files');
 const abort=new AbortController();
 const api=createDirectApi(provider);
 const page=await api('/browse/artists?query=Same+name&offset=1&limit=1','GET',undefined,{signal:abort.signal});
 assert.equal(page.total,2);
 assert.deepEqual(page.items.map(row=>[row.id,row.musicbrainz_id]),[['artist-1',ids[1]]]);
 assert.equal(artistBadge(page.items[0],page.items),`MusicBrainz · ${ids[1]}`);

 const remote=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{
  assert.equal(endpoint,'getArtists');
  return {data:{artists:{index:[{artist:artists}]}},total:null};
 });
 const remotePage=await createDirectApi(remote)('/browse/artists?query=same&offset=1&limit=1');
 assert.deepEqual(remotePage,page);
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

test('connection scope reads current folders and tolerates an unavailable account endpoint',async()=>{
 const id=crypto.randomUUID();
 let stage=0;
 const provider=new SubsonicProvider(id,async(endpoint)=>{
  if(endpoint==='tokenInfo'){
   if(stage)throw Object.assign(Error('Unsupported'),{status:501});
   return {data:{tokenInfo:{username:'synthetic-account'}},total:null};
  }
  assert.equal(endpoint,'getMusicFolders');
  if(stage===2)throw Object.assign(Error('Revoked'),{status:401});
  return {data:{musicFolders:{musicFolder:stage?[{id:2,name:'current'}]:[{id:1,name:'old'},{id:1,name:'duplicate'}]}},total:null};
 });
 const api=createDirectApi(provider);
 assert.deepEqual(await api('/connection-scope'),{username:'synthetic-account',folders:[{id:'1',name:'old'}],total:1});
 stage=1;
 assert.deepEqual(await api('/connection-scope'),{username:null,folders:[{id:'2',name:'current'}],total:1});
 stage=2;
 await assert.rejects(api('/connection-scope'),error=>error.status===401);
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
 assert.deepEqual(final.plan_storage,[{id:final.plans[0].id,stored_bytes:10,shared_bytes:0,reclaimable_bytes:10}]);
 assert.ok(await provider.store.media('a'));
});

test('rolling offline cache keeps permanent files and queue pins and publishes only complete selections',async t=>{
 const path='/player/offline',scope=crypto.randomUUID(),MiB=1024**2;
 const original=navigator;
 Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;delete window.MusicCoreHost;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 const files=new Set(),downloads=[],pruned=[];
 let bytes=20*MiB,broken=false;
 window.MusicCoreHost={request:async(action,body)=>{
  if(action==='media-download'){
   downloads.push(body.id);
   if(broken&&body.id==='d')throw Error('fixture download failed');
   files.add(body.cache_key??body.id);return {bytes};
  }
  assert.equal(action,'media-prune');
  assert.equal(body.connection_id,scope);
  pruned.push(...body.ids);
  for(const key of body.ids)files.delete(key);
  return {removed:body.ids};
 }};
 const provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  if(endpoint==='getPlaylist')return {data:{playlist:{name:'Partial',songCount:2,entry:[{id:'e',title:'e'}]}},total:null};
  assert.equal(endpoint,'getSong');
  return {data:{song:{id:params.id,title:params.id}},total:null};
 });
 const api=createDirectApi(provider);
 const save=(ids,action='rolling-save')=>api(path,'POST',{action,name:'permanent',source:{asset_ids:ids}});
 const setLimit=MiBCount=>api(path,'POST',{action:'rolling-limit',bytes:MiBCount*MiB});
 const rolling=async()=> (await api(path)).plans.find(plan=>plan.id==='rolling-offline-cache');
 const command=async(action,source)=>{
  const current=await api('/playback/current');
  return (await api('/playback/sessions/'+current.id+'/commands','POST',{
   action,source,command_id:crypto.randomUUID(),expected_version:current.version,
  })).session;
 };
 await setLimit(32);
 await save(['a'],'save');
 await save(['a','a']);
 assert.deepEqual((await rolling()).trackIds,['a']);
 await save(['b']);
 assert.deepEqual((await rolling()).trackIds,['b']);
 assert.ok(files.has('a'),'permanent plan must keep its original');
 assert.deepEqual((await command('replace',{offline_plan_id:(await rolling()).id})).queue.map(entry=>entry.asset_id),['b']);
 await save(['c']);
 assert.deepEqual((await rolling()).trackIds,['c']);
 assert.ok(files.has('b'),'playback queue must keep the evicted original');
 await command('clear');
 await api(path,'POST',{action:'auto-refresh'});
 assert.ok(pruned.includes('b'));
 assert.deepEqual([...files].sort(),['a','c']);
 broken=true;
 await assert.rejects(save(['e','d']),/fixture download failed/);
 assert.deepEqual((await rolling()).trackIds,['c']);
 assert.deepEqual([...files].sort(),['a','c'],'failed download must not leak earlier staged files');
 await assert.rejects(api(path,'POST',{action:'rolling-save',source:{playlist_id:'partial'}}),/전체 재생목록/);
 assert.deepEqual((await rolling()).trackIds,['c']);
 broken=false;
 await assert.rejects(save(['d','e']),/순환 보관 한도/);
 assert.deepEqual((await rolling()).trackIds,['c']);
 assert.deepEqual([...files].sort(),['a','c'],'failed batch must not leak staged files');
 await setLimit(64);
 await save(['d']);
 assert.deepEqual((await rolling()).trackIds,['d','c']);
 await setLimit(32);
 assert.deepEqual((await rolling()).trackIds,['d']);
 assert.deepEqual([...files].sort(),['a','d']);
 assert.equal((await api(path)).rolling_limit,32*MiB);
 assert.ok(downloads.includes('d'));
});

test('offline estimates follow shared plans, queue pins and staged downloads through cleanup',async()=>{
 const remote=mock(),provider=new SubsonicProvider(crypto.randomUUID(),remote.request),api=createDirectApi(provider);
 const store=provider.store,path='/player/offline';
 for(const [id,bytes] of [['shared',2],['exclusive',3],['pinned',5],['orphan',7],['staged',11]]){
  const track={id,metadata:{title:id},available:true,library_id:'fixture'};
  await store.saveMedia(track,new Blob([new Uint8Array(bytes)]),100);
 }
 const first={id:'first',name:'manual',trackIds:['shared','exclusive','exclusive','missing','pinned'],bytes:50,updated:1};
 const second={id:'second',name:'playlist',trackIds:['shared'],bytes:2,updated:1,playlistId:'playlist'};
 await store.savePlan(first);
 await store.savePlan(second);
 await store.setPlanAutoRefresh(second.id,'online');
 const automatic=await store.plan(second.id);
 await store.stageRedownload(automatic,'draft',['staged']);
 const current=await api('/playback/current');
 await api(`/playback/sessions/${current.id}/commands`,'POST',{action:'replace',command_id:crypto.randomUUID(),expected_version:current.version,source:{asset_ids:['pinned']}});
 const before=await api(path);
 assert.equal(before.used_bytes,28);
 assert.equal(before.trim_bytes,7);
 assert.deepEqual(before.plan_storage,[
  {id:'first',stored_bytes:10,shared_bytes:2,reclaimable_bytes:3},
  {id:'second',stored_bytes:2,shared_bytes:2,reclaimable_bytes:0},
 ]);
 const removed=await api(path,'POST',{action:'remove',id:first.id});
 assert.equal(before.used_bytes-removed.used_bytes,before.plan_storage[0].reclaimable_bytes);
 const trimmed=await api(path,'POST',{action:'trim'});
 assert.equal(removed.used_bytes-trimmed.used_bytes,before.trim_bytes);
 assert.equal(trimmed.trim_bytes,0);
 assert.equal(trimmed.plans[0].autoRefresh.mode,'online');
 assert.equal(trimmed.plan_storage[0].shared_bytes,0);
 for(const id of ['shared','pinned','staged'])assert.ok(await store.media(id));
});

test('a replaced original keeps the same song ID and old playback while the new version is validated',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 let size,bytes=[1,2,3],errorPage=false;
 const provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  assert.equal(endpoint,'getPlaylist');
  const song={id:'song',title:'Song',size};
  return {data:{playlist:{name:params.id,songCount:2,entry:[song,song]}},total:null};
 });
 const fetchBlob=globalThis.fetch;
 t.mock.method(globalThis,'fetch',async url=>{
  if(String(url).startsWith('blob:'))return fetchBlob(url);
  const query=new URL(url,'https://fixture.invalid').searchParams;
  assert.equal(query.get('id'),'song');assert.equal(query.get('format'),'raw');
  if(errorPage)return new Response('bad',{headers:{'content-type':'application/json'}});
  return new Response(Uint8Array.from(bytes),{headers:{'content-type':'audio/flac'}});
 });
 const api=createDirectApi(provider);
 const save=name=>api(path,'POST',{action:'save',name,source:{playlist_id:name}});
 const {plans:[before]}=await save('linked');
 await save('older copy');
 const command=async(source)=>{
  const current=await api('/playback/current');
  return api('/playback/sessions/'+current.id+'/commands','POST',{action:'replace',command_id:crypto.randomUUID(),expected_version:current.version,source});
 };
 const read=async()=>{
  const current=await api('/playback/current');
  const ticket=await api('/playback/sessions/'+current.id+'/output/ticket','POST',{context:'local'});
  return [...new Uint8Array(await (await fetch(ticket.url)).arrayBuffer())];
 };
 await command({offline_plan_id:before.id});
 assert.deepEqual(await read(),[1,2,3]);
 const refresh=()=>api(path,'POST',{action:'refresh',id:before.id});
 size=4;
 await assert.rejects(refresh(),/원본 크기/);
 errorPage=true;await assert.rejects(retryPendingSave(api,path),/원본 대신 오류 문서/);errorPage=false;
 assert.deepEqual((await api(path)).plans.find(p=>p.id===before.id),before);
 assert.deepEqual(await read(),[1,2,3]);
 bytes=[4,5,6,7];
 const after=await retryPendingSave(api,path),updated=after.plans.find(p=>p.id===before.id);
 assert.match(updated.trackIds[0],/^direct-original:[a-f0-9]{64}$/);
 assert.deepEqual(updated.trackIds,[updated.trackIds[0],updated.trackIds[0]]);
 assert.equal(updated.bytes,4);
 assert.deepEqual(await read(),[1,2,3]);
 const newQueue=await command({offline_plan_id:before.id});
 assert.deepEqual(newQueue.session.queue.map(entry=>entry.asset_id),['song','song']);
 assert.deepEqual(await read(),[4,5,6,7]);
 const older=after.plans.find(p=>p.name==='older copy');
 await command({offline_plan_id:older.id});
 assert.deepEqual(await read(),[1,2,3]);
 await command({asset_ids:['song']});
 assert.deepEqual(await read(),[4,5,6,7]);
});

test('a new media source tag triggers automatic replacement even when byte count is unchanged',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 globalThis.document={hidden:false};globalThis.location={hostname:'localhost'};
 t.after(()=>{delete globalThis.document;delete globalThis.location;});
 let tag='first',bytes=[1,2,3],requests=0;
 const provider=new SubsonicProvider(scope,async()=>({data:{playlist:{name:'remote',entry:[{id:'song',title:'Song',size:3,sourceMediaTag:tag}]}},total:null}));
 t.mock.method(globalThis,'fetch',async()=>{requests++;return new Response(Uint8Array.from(bytes));});
 const api=createDirectApi(provider);
 const {plans:[before]}=await api(path,'POST',{action:'save',name:'remote',source:{playlist_id:'list'}});
 await api(path,'POST',{action:'auto-setting',id:before.id,mode:'online'});
 tag='second';bytes=[4,5,6];
 await api(path,'POST',{action:'auto-refresh'});
 const {plans:[after]}=await api(path);
 assert.notEqual(after.trackIds[0],before.trackIds[0]);assert.equal(after.bytes,before.bytes);
 assert.equal(after.autoRefresh.failed,false);
 await api(path,'POST',{action:'refresh',id:before.id});
 assert.equal(requests,2);
});

test('manual redownload replaces same-length originals and resumes staged files after reopening',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 globalThis.document={hidden:false};globalThis.location={hostname:'localhost'};
 t.after(()=>{delete globalThis.document;delete globalThis.location;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 let fetchingNew=false,fail=true,playlistCalls=0;
 const entries=['a','b','a'].map(id=>({id,title:id,size:3}));
 const remote=async endpoint=>{
  assert.equal(endpoint,'getPlaylist');playlistCalls++;
  return {data:{playlist:{name:'Remote',songCount:3,entry:entries}},total:null};
 };
 const provider=new SubsonicProvider(scope,remote);
 const downloads=[];
 t.mock.method(globalThis,'fetch',async(url,options)=>{
  const id=new URL(url,'https://fixture.invalid').searchParams.get('id');
  assert.equal(options.cache,'no-store');downloads.push(id);
  if(fetchingNew&&id==='b'&&fail)return new Response('',{status:503});
  return new Response(Uint8Array.from(fetchingNew?[4,5,6]:[1,2,3]));
 });
 let api=createDirectApi(provider);
 const {plans:[before]}=await api(path,'POST',{action:'save',name:'saved',source:{playlist_id:'list'}});
 await api(path,'POST',{action:'auto-setting',id:before.id,mode:'online'});
 fetchingNew=true;
 await assert.rejects(api(path,'POST',{action:'redownload',id:before.id}),/503/);
 const stopped=await api(path),stage=stopped.plans[0].redownloadId;
 assert.ok(stage);
 assert.deepEqual(stopped.plans[0].trackIds,before.trackIds);
 assert.equal(stopped.download.done,1);
 assert.equal(stopped.used_bytes,9);
 const preserved=await api(path,'POST',{action:'trim'});
 assert.equal(preserved.used_bytes,9);
 await api(path,'POST',{action:'auto-refresh'});
 assert.equal(playlistCalls,2);
 await assert.rejects(api(path,'POST',{action:'refresh',id:before.id}),/계속하거나 취소/);
 assert.deepEqual(await provider.store.stagedMediaKeys(),await provider.store.get('offline-redownload:'+stage));
 fail=false;api=createDirectApi(new SubsonicProvider(scope,remote));
 const {plans:[updated],used_bytes,download}=await api(path,'POST',{action:'redownload',id:before.id});
 assert.equal(updated.id,before.id);
 assert.equal(updated.redownloadId,undefined);
 assert.notEqual(updated.trackIds[0],before.trackIds[0]);
 assert.equal(updated.trackIds[0],updated.trackIds[2]);
 assert.equal(updated.autoRefresh.mode,'online');
 assert.equal(used_bytes,6);assert.equal(download,null);
 await assert.rejects(api(path,'POST',{action:'redownload',id:before.id,expected_updated:before.updated,expected_redownload_id:stage}),/상태가 바뀌었습니다/);
 assert.deepEqual(downloads,['a','b','a','b','b']);
 assert.deepEqual(await provider.store.stagedMediaKeys(),[]);
 assert.deepEqual((await provider.store.savedTracks(before.id)).map(track=>track.id),['a','b','a']);
 assert.deepEqual([...new Uint8Array(await (await provider.store.media(updated.trackIds[0])).arrayBuffer())],[4,5,6]);
});

test('stopping and cancelling a selected-song redownload keeps the prior file and retires only staging',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 t.after(()=>Object.defineProperty(globalThis,'navigator',{value:original,configurable:true}));
 const requested=[],provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  assert.equal(endpoint,'getSong');requested.push(params.id);
  return {data:{song:{id:params.id,title:params.id}},total:null};
 });
 const api=createDirectApi(provider);
 let staged=false,start;
 const downloading=new Promise(resolve=>{start=resolve;});
 t.mock.method(globalThis,'fetch',async(url,{signal})=>{
  const id=new URL(url,'https://fixture.invalid').searchParams.get('id');
  if(staged&&id==='b'){
   start();
   await new Promise((resolve,reject)=>signal.addEventListener('abort',()=>reject(signal.reason),{once:true}));
  }
  return new Response(Uint8Array.from(staged?[4,5,6]:[1,2,3]));
 });
 const {plans:[before]}=await api(path,'POST',{action:'save',name:'selected',source:{asset_ids:['a','b','a']}});
 requested.length=0;staged=true;
 const controller=new AbortController(),pending=api(path,'POST',{action:'redownload',id:before.id},{signal:controller.signal});
 await downloading;controller.abort();
 await assert.rejects(pending,{name:'AbortError'});
 assert.deepEqual(requested,['a','b']);
 const waiting=await api(path),stage=waiting.plans[0].redownloadId;
 assert.ok(stage);
 assert.equal(waiting.download.error,'원본 받기 일시 중단');
 assert.equal(waiting.used_bytes,9);
 const done=await api(path,'POST',{action:'redownload-cancel',id:before.id});
 assert.deepEqual(done.plans,[before]);
 assert.equal(done.used_bytes,6);
 assert.equal(done.download,undefined);
 assert.deepEqual(await provider.store.stagedMediaKeys(),[]);
 assert.deepEqual([...new Uint8Array(await (await provider.store.media('a')).arrayBuffer())],[1,2,3]);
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

test('refreshing a direct playlist requires a fresh complete list and preserves the previous playable order on failure',async t=>{
 const path='/player/offline', playlistId='server-playlist';
 let entries=['a','a'],songCount=2,online=true,failDownload=false;
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params)=>{
  assert.equal(endpoint,'getPlaylist');assert.deepEqual(params,{id:playlistId});
  if(!online)throw Error('server disconnected');
  return {data:{playlist:{id:playlistId,name:'Server',songCount,entry:entries.map(id=>({id,title:id}))}},total:null};
 });
 const api=createDirectApi(provider),fetches=[];
 t.mock.method(globalThis,'fetch',async url=>{
  const id=new URL(url,'https://player.invalid').searchParams.get('id');
  fetches.push(id);
  return id==='c'&&failDownload?new Response('',{status:503}):new Response(new Uint8Array([1,2,3]));
 });
 const {plans:[before]}=await api(path,'POST',{action:'save',name:'saved',source:{playlist_id:playlistId,expected_playlist_version:1}});
 assert.equal(before.playlistId,playlistId);
 const refresh=()=>api(path,'POST',{action:'refresh',id:before.id});
 const checkOld=async()=>{
  assert.deepEqual((await api(path)).plans,[before]);
  assert.deepEqual((await provider.store.savedTracks(before.id)).map(track=>track.id),['a','a']);
 };
 online=false;
 assert.deepEqual((await provider.playlist(playlistId)).items.map(track=>track.id),['a','a']);
 await assert.rejects(refresh(),/server disconnected/);
 await checkOld();
 online=true;entries=['a'];songCount=2;
 await assert.rejects(retryPendingSave(api,path),/전체 재생목록/);
 await checkOld();
 entries=[];songCount=0;
 await assert.rejects(retryPendingSave(api,path),/비어 있어/);
 await checkOld();
 entries=['b','c','b'];songCount=3;failDownload=true;
 await assert.rejects(retryPendingSave(api,path),/503/);
 await checkOld();
 assert.equal((await api(path)).download.done,1);
 failDownload=false;
 const {plans:[after],download}=await retryPendingSave(api,path);
 assert.equal(after.id,before.id);
 assert.equal(after.name,before.name);
 assert.ok(after.updated>before.updated);
 assert.deepEqual(after.trackIds,['b','c','b']);
 assert.equal(after.bytes,6);
 assert.equal(download,null);
 assert.deepEqual(fetches,['a','b','c','c']);
 assert.ok(await provider.store.media('a'));
 await api(path,'POST',{action:'trim'});
 assert.equal(await provider.store.media('a'),undefined);
});

test('direct genre refresh verifies all pages before replacing a completed plan',async t=>{
 const path='/player/offline',source={genre:'Café Synth'};
 const scope=crypto.randomUUID(),big=Array.from({length:501},(_,i)=>'song-'+i);
 let songs=['a'],mode='stable',countReads=0,pageReads=0;
 const reset=(value,next=songs)=>{mode=value;songs=next;countReads=0;pageReads=0;};
 const requests=[];
 const request=async(endpoint,params)=>{
  requests.push(endpoint);
  if(mode==='offline')throw Error('fixture server disconnected');
  if(endpoint==='getGenres'){
   countReads++;
   const songCount=mode==='over-limit'?5001:mode==='count-changed'&&countReads>1?songs.length+1:songs.length;
   return {data:{genres:{genre:[{value:source.genre,songCount}]}},total:null};
  }
  assert.equal(endpoint,'getSongsByGenre');
  assert.equal(params.genre,source.genre);
  assert.equal(params.count,500);
  pageReads++;
  let page=songs.slice(params.offset,params.offset+params.count);
  if(params.offset===500){
   if(mode==='short')page=[];
   if(mode==='duplicate')page=[songs[0]];
   if(mode==='replacement'&&pageReads>2)page=['changed-during-verification'];
  }
  return {data:{songsByGenre:{song:page.map(id=>({id,title:id}))}},total:null};
 };
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const fetches=[];
 t.mock.method(globalThis,'fetch',async url=>{
  fetches.push(new URL(url,'https://player.invalid').searchParams.get('id'));
  return new Response(new Uint8Array([1,2,3]));
 });
 let api=createDirectApi(new SubsonicProvider(scope,request));
 const save=()=>api(path,'POST',{action:'save',source,name:'장르 · Café Synth'});
 const {plans:[first]}=await save();
 assert.equal(first.genre,source.genre);
 assert.deepEqual((await save()).plans.map(plan=>plan.id),[first.id]);
 const {plans:[before]}=await api(path);
 const refresh=()=>api(path,'POST',{action:'refresh',id:first.id});
 for(const [failure,rows,message] of [
  ['offline',big,/disconnected/],['short',big,/전체 곡/],['duplicate',big,/전체 곡/],
  ['replacement',big,/전체 곡/],['count-changed',['b','c'],/전체 곡/],
  ['over-limit',big,/5,000/],['stable',[],/비어 있어/],
 ]){
  reset(failure,rows);
  await assert.rejects(refresh(),message);
  assert.deepEqual((await api(path)).plans,[before]);
  await discardPendingSave(api,path);
 }
 assert.deepEqual(fetches,['a']);
 const playback=await api('/playback/current');
 const offline=await api(`/playback/sessions/${scope}/commands`,'POST',{command_id:'saved-genre',expected_version:playback.version,
  action:'replace',source:{offline_plan_id:first.id}});
 assert.equal(offline.session.current.asset_id,'a');
 await api(path,'POST',{action:'auto-setting',id:first.id,mode:'online'});
 api=createDirectApi(new SubsonicProvider(scope,request));
 reset('stable',['b','a']);
 await api(path,'POST',{action:'auto-refresh'});
 const {plans:[after]}=await api(path);
 assert.equal(after.id,first.id);
 assert.equal(after.genre,source.genre);
 assert.deepEqual(after.trackIds,['b','a']);
 assert.equal(after.autoRefresh.failed,false);
 assert.deepEqual(fetches,['a','b']);
 assert.equal(requests.includes('search3'),false);
 await assert.rejects(api(path,'POST',{action:'save',source:{...source,asset_ids:['a']},name:'invalid'}),/범위를 확인/);
});

test('direct artist plans use exact credits and preserve the saved copy if the server changes during refresh',async t=>{
 const path='/player/offline',source={artist_id:'artist-a'},scope=crypto.randomUUID();
 const credit=id=>({id,name:'Same Name'});
 const song=(id,credits)=>({id,title:id,...credits});
 const own=[song('c',{artistId:'other'})];
 let compil=[song('a',{artists:[credit('artist-b'),credit(source.artist_id)]}),song('excluded',{artistId:'artist-b',artist:'Same Name'})];
 let mode='stable',albumReads=0,artistReads=0;
 const reset=value=>{mode=value;albumReads=0;artistReads=0;};
 const request=async(endpoint,{id})=>{
  if(mode==='offline')throw Error('fixture server disconnected');
  if(endpoint==='getArtist'){
   assert.equal(id,source.artist_id);
   artistReads++;
   const album=mode==='empty'?[]:mode==='album-replaced'&&artistReads===2?[{id:'own'},{id:'changed'}]:[{id:'own'},{id:'compil'}];
   const count=mode==='album-count'?{albumCount:album.length+1}:{};
   return {data:{artist:{id,album,...count}},total:null};
  }
  assert.equal(endpoint,'getAlbum');
  if(id==='own')return {data:{album:{id,artistId:source.artist_id,songCount:own.length,song:own}},total:null};
  assert.equal(id,'compil');
  albumReads++;
  let rows=compil;
  if(mode==='short')rows=rows.slice(0,-1);
  if(mode==='duplicate')rows=[rows[0],rows[0]];
  if(mode==='song-replaced'&&albumReads===2)rows=[rows[0],song('changed',{artistId:'artist-b'})];
  if(mode==='credit-changed'&&albumReads===2)rows=[song('a',{artistId:'artist-b'}),rows[1]];
  return {data:{album:{id,artistId:'various',songCount:compil.length,song:rows}},total:null};
 };
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;});
 const fetches=[];
 t.mock.method(globalThis,'fetch',async url=>{
  fetches.push(new URL(url,'https://player.invalid').searchParams.get('id'));
  return new Response(new Uint8Array([1,2,3]));
 });
 let api=createDirectApi(new SubsonicProvider(scope,request));
 const save=()=>api(path,'POST',{action:'save',source,name:'Artist'});
 const {plans:[first]}=await save();
 assert.deepEqual(first.artistSource,source);
 assert.deepEqual(first.trackIds,['a','c']);
 assert.deepEqual((await save()).plans.map(plan=>plan.id),[first.id]);
 const {plans:[before]}=await api(path);
 for(const [failure,message] of [
  ['offline',/disconnected/],['empty',/기존 보관 목록/],...['album-count','album-replaced','short','duplicate','song-replaced','credit-changed'].map(value=>[value,/앨범과 곡을 모두 확인/]),
 ]){
  reset(failure);
  await assert.rejects(api(path,'POST',{action:'refresh',id:first.id}),message);
  assert.deepEqual((await api(path)).plans,[before]);
  await discardPendingSave(api,path);
 }
 assert.deepEqual(fetches,['a','c']);
 const playback=await api('/playback/current');
 const offline=await api(`/playback/sessions/${scope}/commands`,'POST',{command_id:'saved-artist',expected_version:playback.version,
  action:'replace',source:{offline_plan_id:first.id}});
 assert.equal(offline.session.current.asset_id,'a');
 await api(path,'POST',{action:'auto-setting',id:first.id,mode:'online'});
 api=createDirectApi(new SubsonicProvider(scope,request));
 reset('stable');
 compil=[...compil,song('b',{albumArtists:[credit(source.artist_id)]})];
 await api(path,'POST',{action:'auto-refresh'});
 const {plans:[after]}=await api(path);
 assert.equal(after.id,first.id);
 assert.deepEqual(after.artistSource,source);
 assert.deepEqual(after.trackIds,['a','b','c']);
 assert.equal(after.autoRefresh.failed,false);
 assert.deepEqual(fetches,['a','c','b']);
 await assert.rejects(api(path,'POST',{action:'save',source:{...source,artist_role:'composer'},name:'invalid'}),/범위를 확인/);
 const otherApi=createDirectApi(new SubsonicProvider(crypto.randomUUID(),request,'jellyfin'));
 await assert.rejects(otherApi(path,'POST',{action:'save',source,name:'unsupported'}),/범위를 확인/);
});

test('refresh cannot resurrect a plan removed by another window',async t=>{
 const path='/player/offline',playlistId='server-list';
 let song='a';
 const provider=new SubsonicProvider(crypto.randomUUID(),async()=>({data:{playlist:{id:playlistId,name:'server',entry:[{id:song,title:song}]}},total:null}));
 const first=createDirectApi(provider),second=createDirectApi(provider);
 let release,started;
 const pending=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 t.mock.method(globalThis,'fetch',async url=>{
  if(new URL(url,'https://player.invalid').searchParams.get('id')==='b'){started();await gate;}
  return new Response(new Uint8Array([1,2,3]));
 });
 const {plans:[plan]}=await first(path,'POST',{action:'save',name:'saved',source:{playlist_id:playlistId}});
 song='b';
 const refreshing=first(path,'POST',{action:'refresh',id:plan.id});
 await pending;
 try{await second(path,'POST',{action:'remove',id:plan.id});}
 finally{release();}
 await assert.rejects(refreshing,/보관 목록 또는 저장 파일이 변경/);
 assert.deepEqual((await first(path)).plans,[]);
});

test('automatic direct refresh is opt-in, respects network and visibility, and survives reopening',async t=>{
 const path='/player/offline',playlistId='server-list',scope=crypto.randomUUID();
 let songs=['a'],requests=0,network='metered',time=Date.now()+60_000,downloadFails=false;
 t.mock.method(Date,'now',()=>time);
 globalThis.location={hostname:'127.0.0.1'};
 globalThis.document={hidden:false};
 t.after(()=>{delete window.MusicCoreDesktop;delete window.MusicCoreHost;delete globalThis.location;delete globalThis.document;});
 const request=async()=>{requests++;return {data:{playlist:{name:'server',entry:songs.map(id=>({id,title:id}))}},total:null};};
 const fetches=[];
 t.mock.method(globalThis,'fetch',async url=>{
  const id=new URL(url,'https://player.invalid').searchParams.get('id');fetches.push(id);
  return downloadFails?new Response('',{status:503}):new Response(new Uint8Array([1,2,3]));
 });
 let api=createDirectApi(new SubsonicProvider(scope,request));
 const {plans:[plan]}=await api(path,'POST',{action:'save',name:'saved',source:{playlist_id:playlistId}});
 const auto=()=>api(path,'POST',{action:'auto-refresh'});
 const state=async()=>(await api(path)).plans[0];
 await auto();
 assert.equal(requests,1);
 await api(path,'POST',{action:'auto-setting',id:plan.id,mode:'unmetered'});
 api=createDirectApi(new SubsonicProvider(scope,request));
 songs=['b','a','b'];
 await auto();
 assert.equal(requests,1);
 window.MusicCoreDesktop={platform:'win32',snapshot:async()=>({network})};
 time+=60_000;
 await auto();
 assert.equal(requests,1);
 network='unmetered';time+=60_000;document.hidden=true;
 await auto();
 assert.equal(requests,1);
 document.hidden=false;
 await auto();
 assert.deepEqual((await state()).trackIds,songs);
 assert.deepEqual(fetches,['a','b']);
 const updated=(await state()).updated;
 assert.equal((await state()).autoRefresh.last,time);
 await auto();
 assert.equal(requests,2);
 time+=6*60*60_000;
 await auto();
 assert.equal(requests,3);
 assert.deepEqual(fetches,['a','b']);
 assert.equal((await state()).updated,updated);
 songs=['c'];downloadFails=true;time+=6*60*60_000;
 await auto();
 assert.deepEqual((await state()).trackIds,['b','a','b']);
 assert.equal((await state()).autoRefresh.failed,true);
 assert.equal((await state()).autoRefresh.failure,'connection');
 await auto();
 assert.equal(requests,4);
 time+=15*60_000;downloadFails=false;
 await auto();
 assert.deepEqual((await state()).trackIds,['c']);
 assert.equal((await state()).autoRefresh.failed,false);
 assert.equal((await state()).autoRefresh.failure,undefined);

 songs=['d'];time+=6*60*60_000;
 const retainedBytes=(await api(path)).used_bytes;
 await api(path,'POST',{action:'limit',bytes:retainedBytes});
 await auto();
 const failed=await state();
 assert.deepEqual(failed.trackIds,['c']);
 assert.equal(failed.autoRefresh.failure,'storage');
 assert.equal(failed.autoRefresh.next,time+15*60_000);
 assert.equal((await api(path)).used_bytes,retainedBytes);
 await api(path,'POST',{action:'limit',bytes:retainedBytes+3});
 const {plans:[recovered]}=await api(path,'POST',{action:'refresh',id:plan.id});
 assert.deepEqual(recovered.trackIds,['d']);
 assert.deepEqual(recovered.autoRefresh,{mode:'unmetered',last:time,next:time+6*60*60_000,failed:false});
 const checked=requests;
 await auto();
 assert.equal(requests,checked,'a successful manual retry reschedules the automatic check');

 songs=['e'];time+=6*60*60_000;
 let nativeFailure='비종량제 연결을 기다립니다.';
 window.MusicCoreHost={request:async(action,body)=>{
  if(action==='media-download')throw Error(nativeFailure);
  if(action==='media-prune')return {removed:body.ids};
  throw Error(action);
 }};
 await auto();
 assert.deepEqual((await state()).trackIds,['d']);
 assert.equal((await state()).autoRefresh.failed,false);
 assert.equal((await state()).autoRefresh.last,recovered.autoRefresh.last);
 assert.equal((await state()).autoRefresh.next,time+60_000);
 nativeFailure="Error invoking remote method 'music-core-connections': Error: 원본 다운로드 실패 (403).";
 time+=60_000;
 await auto();
 assert.deepEqual((await state()).trackIds,['d']);
 assert.equal((await state()).autoRefresh.failure,'auth');
 assert.equal((await api(path)).download,null);
});

test('only one window refreshes a due plan and switching it off prevents publication',async t=>{
 const path='/player/offline',playlistId='server-list';
 globalThis.location={hostname:'localhost'};globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.location;delete globalThis.document;});
 let song='a',requests=0;
 const provider=new SubsonicProvider(crypto.randomUUID(),async()=>{
  requests++;
  return {data:{playlist:{name:'server',entry:[{id:song,title:song}]}},total:null};
 });
 const first=createDirectApi(provider),second=createDirectApi(provider);
 let release,started;
 const pending=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 t.mock.method(globalThis,'fetch',async url=>{
  if(new URL(url,'https://player.invalid').searchParams.get('id')==='b'){started();await gate;}
  return new Response(new Uint8Array([1,2,3]));
 });
 const {plans:[plan]}=await first(path,'POST',{action:'save',name:'saved',source:{playlist_id:playlistId}});
 await first(path,'POST',{action:'auto-setting',id:plan.id,mode:'online'});
 song='b';
 const refreshing=first(path,'POST',{action:'auto-refresh'});
 await pending;
 try{
  await second(path,'POST',{action:'auto-refresh'});
  assert.equal(requests,2);
  await first(path,'POST',{action:'auto-setting',id:plan.id,mode:null});
 }finally{release();}
 await refreshing;
 assert.deepEqual((await second(path)).plans,[plan]);
 assert.deepEqual((await provider.store.savedTracks(plan.id)).map(track=>track.id),['a']);
});

test('favorites only release confirmed removals and preserve other plans and the saved queue',async t=>{
 const path='/player/offline',scope=crypto.randomUUID(),song=id=>({id,title:id});
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 let favorites=['a','b','c'],unstable=false,reads=0,time=Date.now()+60_000;
 t.mock.method(Date,'now',()=>time);
 globalThis.document={hidden:false};
 window.MusicCoreDesktop={platform:'linux',snapshot:async()=>({network:'unmetered'})};
 t.after(()=>{delete globalThis.document;delete window.MusicCoreDesktop;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 const provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  if(endpoint==='getStarred2'){
   reads++;
   const rows=(unstable&&reads%2===1?[]:favorites).map(song);
   return {data:{starred2:rows.length?{song:rows}:{}},total:null};
  }
  if(endpoint==='getPlaylist')return {data:{playlist:{id:params.id,name:'other',entry:[song('a')]}},total:null};
  if(endpoint==='getSong')return {data:{song:song(params.id)},total:null};
  throw Error(endpoint);
 });
 const downloads=[];
 t.mock.method(globalThis,'fetch',async url=>{
  downloads.push(new URL(url,'https://player.invalid').searchParams.get('id'));
  return new Response(new Uint8Array([1,2,3]));
 });
 const api=createDirectApi(provider);
 const save=source=>api(path,'POST',{action:'save',name:'Saved',source});
 await save({playlist_id:'shared'});
 const initial=(await save({favorites:true})).plans.find(plan=>plan.favorites);
 assert.deepEqual(initial.trackIds,['a','b','c']);
 assert.equal(initial.autoRefresh.mode,'unmetered');
 assert.deepEqual(downloads,['a','b','c']);
 await api(path,'POST',{action:'auto-setting',id:initial.id,mode:null});
 assert.equal((await save({favorites:true})).plans.filter(plan=>plan.favorites).length,1);
 assert.equal((await api(path)).plans.find(plan=>plan.favorites).autoRefresh.mode,'unmetered');
 const playback=await api('/playback/current');
 await api(`/playback/sessions/${scope}/commands`,'POST',{command_id:'keep-b',expected_version:playback.version,
  action:'replace',source:{asset_ids:['b']}});
 const refresh=()=>api(path,'POST',{action:'refresh',id:initial.id});
 const current=async()=>(await api(path)).plans.find(plan=>plan.favorites);
 unstable=true;
 await assert.rejects(refresh(),/좋아요 곡 전체/);
 assert.deepEqual((await current()).trackIds,['a','b','c']);
 unstable=false;
 const pending='favorite:c';
 await provider.store.enqueue({id:pending,endpoint:'unstar',params:{id:'c'},created:time});
 await assert.rejects(retryPendingSave(api,path),/좋아요 변경을 서버에 전송/);
 await discardPendingSave(api,path);
 await provider.store.discard(pending);
 favorites=[];time=(await current()).autoRefresh.next+1;
 await api(path,'POST',{action:'auto-refresh'});
 assert.deepEqual((await current()).trackIds,[]);
 assert.equal((await current()).autoRefresh.failed,false);
 assert.ok(await provider.store.media('a'),'other plan keeps its copy');
 assert.ok(await provider.store.media('b'),'saved queue keeps its copy');
 assert.equal(await provider.store.media('c'),undefined,'unreferenced original is retired');
 assert.deepEqual(downloads,['a','b','c']);
});

test('the foreground scheduler aborts on hide and disposes its listeners on account change',async t=>{
 globalThis.document=Object.assign(new EventTarget(),{hidden:false});
 t.after(()=>{delete globalThis.document;});
 const signals=[];
 const dispose=startOfflineAutoRefresh(async(path,method,body,{signal})=>{
  assert.deepEqual([path,method,body],['/player/offline','POST',{action:'auto-refresh'}]);
  signals.push(signal);
  await new Promise(resolve=>signal.addEventListener('abort',resolve,{once:true}));
 });
 try{
  assert.equal(signals.length,1);
  document.hidden=true;document.dispatchEvent(new Event('visibilitychange'));
  assert.equal(signals[0].aborted,true);
  await new Promise(resolve=>setImmediate(resolve));
  document.hidden=false;window.dispatchEvent(new Event('music-core-visibility'));
  assert.equal(signals.length,2);
 }finally{dispose();}
 assert.equal(signals[1].aborted,true);
 window.dispatchEvent(new Event('online'));
 assert.equal(signals.length,2);
});

test('failed saves retain unpublished files and require explicit discard before a new request',async t=>{
 const path='/player/offline',scope=crypto.randomUUID(),original=navigator;
 Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 t.after(()=>Object.defineProperty(globalThis,'navigator',{value:original,configurable:true}));
 let songs=['b','c'];
 const provider=new SubsonicProvider(scope,async()=>({data:{playlist:{name:'linked',entry:songs.map(id=>({id,title:id}))}},total:null}));
 t.mock.method(globalThis,'fetch',async url=>{
  const id=new URL(url,'https://player.invalid').searchParams.get('id');
  return id==='c'?new Response('',{status:503}):new Response(new Uint8Array([1,2,3]));
 });
 const api=createDirectApi(provider);
 await api(path,'POST',{action:'limit',bytes:9});
 const save=()=>api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'linked'}});
 await assert.rejects(save(),/503/);
 const initial=await api(path);
 assert.deepEqual(initial.plans,[]);
 assert.equal(initial.used_bytes,3);
 assert.equal(initial.pending_save.done,1);
 songs=['a'];
 await assert.rejects(save(),/기존 보관 다운로드/);
 assert.deepEqual((await api(path)).pending_save,initial.pending_save);
 assert.ok(await provider.store.media('b'));
 await discardPendingSave(api,path);
 assert.equal(await provider.store.media('b'),undefined);
 const {plans:[plan]}=await save();
 songs=['b','c'];
 await assert.rejects(api(path,'POST',{action:'refresh',id:plan.id}),/503/);
 const failed=await api(path);
 assert.equal(failed.used_bytes,6);
 assert.deepEqual(failed.plans,[plan]);
 assert.ok(await provider.store.media('b'));
 assert.deepEqual([...new Uint8Array(await (await provider.store.media('a')).arrayBuffer())],[1,2,3]);
 songs=['d','e','d'];
 await assert.rejects(createDirectApi(provider)(path,'POST',{action:'refresh',id:plan.id}),/기존 보관 다운로드/);
 assert.deepEqual((await api(path)).pending_save,failed.pending_save);
 await discardPendingSave(api,path);
 const next=await createDirectApi(provider)(path,'POST',{action:'refresh',id:plan.id});
 assert.deepEqual(next.plans[0].trackIds,songs);
 assert.equal(next.used_bytes,6);
});

test('native refresh waits for its writer and reopened discard reclaims interrupted staging',async t=>{
 const path='/player/offline',scope=crypto.randomUUID(),original=navigator;
 Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 t.after(()=>{delete window.MusicCoreNativeBridge;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 let release,started;
 const downloading=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 const files=new Set(),pruned=[];
 window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){
  const {id,action,body}=JSON.parse(raw);
  const reply=result=>queueMicrotask(()=>this.onmessage({data:JSON.stringify({id,result})}));
  if(action==='direct-status'){reply({});return;}
  assert.equal(body.connection_id,scope);
  if(action==='direct-download'){
   const complete=()=>{files.add(body.id);reply({bytes:3});};
   if(body.id==='b'){started();void gate.then(complete);}else complete();
   return;
  }
  assert.equal(action,'direct-prune');
  for(const key of body.ids){files.delete(key);pruned.push(key);}
  reply({removed:body.ids});
 }};
 let songs=['a'];
 const provider=new SubsonicProvider(scope,async()=>({data:{playlist:{name:'linked',entry:songs.map(id=>({id,title:id}))}},total:null}));
 const api=createDirectApi(provider);
 const {plans:[plan]}=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'linked'}});
 songs=['b'];
 const abort=new AbortController(),pending=api(path,'POST',{action:'refresh',id:plan.id},{signal:abort.signal});
 const cancelled=assert.rejects(pending,{name:'AbortError'});
 await downloading;
 abort.abort();
 try{
  await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(pruned,[]);
 }finally{release();}
 await cancelled;
 assert.deepEqual(pruned,[]);
 assert.deepEqual([...files],['a','b']);
 const restarted=createDirectApi(provider);
 const interrupted=await restarted(path);
 assert.deepEqual(interrupted.plans,[plan]);
 assert.ok(interrupted.pending_save);
 await restarted(path,'POST',{action:'discard-save',id:interrupted.pending_save.id});
 assert.deepEqual(pruned,['b']);
 assert.deepEqual([...files],['a']);

 // Simulate the view closing after the native rename and before indexing the file.
 await provider.store.stagePlanMedia(['interrupted']);
 files.add('interrupted');
 songs=['d'];
 const reopened=await createDirectApi(provider)(path,'POST',{action:'refresh',id:plan.id});
 assert.deepEqual(pruned,['b','interrupted','a']);
 assert.deepEqual([...files],['d']);
 assert.deepEqual(reopened.plans[0].trackIds,['d']);
 assert.equal(await provider.store.get('offline-retired'),undefined);
});

test('refresh reclaims only retired files outside other plans and the saved playback queue',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 let entries=['a','b','c'];
 const provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  const ids=params.id==='linked'?entries:['b'];
  if(endpoint==='getPlaylist')return {data:{playlist:{name:params.id,entry:ids.map(id=>({id,title:id}))}},total:null};
  throw Error(endpoint);
 });
 const api=createDirectApi(provider);
 t.mock.method(globalThis,'fetch',async()=>new Response(new Uint8Array([1,2,3])));
 const {plans:[linked]}=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'linked'}});
 await api(path,'POST',{action:'save',name:'other',source:{playlist_id:'other'}});
 const command=async(action,source)=>{
  const state=await api('/playback/current');
  return api('/playback/sessions/'+state.id+'/commands','POST',{action,expected_version:state.version,command_id:crypto.randomUUID(),source});
 };
 await command('replace',{asset_ids:['a']});
 entries=['d','d'];
 const after=await api(path,'POST',{action:'refresh',id:linked.id});
 assert.equal(after.used_bytes,9);
 assert.deepEqual(after.plans.find(p=>p.id===linked.id).trackIds,['d','d']);
 assert.ok(await provider.store.media('a'));
 assert.ok(await provider.store.media('b'));
 assert.equal(await provider.store.media('c'),undefined);
 assert.deepEqual((await provider.store.get('offline-retired')).sort(),['a','b']);
 await command('clear');
 await api(path,'POST',{action:'auto-refresh'});
 assert.equal(await provider.store.media('a'),undefined);
 assert.ok(await provider.store.media('b'));
 assert.equal((await api(path)).used_bytes,6);
});

test('failed native pruning leaves a durable retry and another window cannot publish while deletion is pending',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 globalThis.document={hidden:false};
 t.after(()=>{delete globalThis.document;delete window.MusicCoreHost;Object.defineProperty(globalThis,'navigator',{value:original,configurable:true});});
 let entries=['a'],fail=true;
 const files=new Set(),pruned=[];
 let release,started;
 const pending=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 window.MusicCoreHost={request:async(action,body)=>{
  if(action==='media-download'){files.add(body.id);return {bytes:3};}
  assert.equal(action,'media-prune');assert.equal(body.connection_id,scope);
  pruned.push([...body.ids]);
  for(const id of body.ids)files.delete(id);
  if(fail)throw Error('lost deletion acknowledgement');
  started();await gate;
  return {removed:body.ids};
 }};
 const provider=new SubsonicProvider(scope,async(_endpoint,params)=>{
  const ids=params.id==='linked'?entries:['a'];
  return {data:{playlist:{name:params.id,entry:ids.map(id=>({id,title:id}))}},total:null};
 });
 const api=createDirectApi(provider),reopened=createDirectApi(provider);
 const {plans:[plan]}=await api(path,'POST',{action:'save',name:'linked',source:{playlist_id:'linked'}});
 entries=['b'];
 const after=await api(path,'POST',{action:'refresh',id:plan.id});
 assert.equal(after.reclaim_error,true);
 assert.equal(after.used_bytes,6);
 assert.deepEqual(after.plans[0].trackIds,['b']);
 fail=false;
 const retry=reopened(path,'POST',{action:'auto-refresh'});
 await pending;
 let saveSettled=false;
 const saving=api(path,'POST',{action:'save',name:'other',source:{playlist_id:'other'}}).then(value=>{saveSettled=true;return value;});
 try {
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(saveSettled,false);
  assert.deepEqual([...files],['b']);
 }finally{release();}
 await retry;
 const final=await saving;
 assert.equal(final.reclaim_error,null);
 assert.equal(final.used_bytes,6);
 assert.deepEqual(pruned,[['a'],['a']]);
 assert.deepEqual([...files],['b','a']);
});


test('desktop direct transport retains a login failure and refuses a cached server status',async t=>{
 let denied=false;
 window.MusicCoreHost={request:async()=>denied?{error:'로그인 정보 오류',status:401}:{result:{data:{scanStatus:{count:2}},total:null}}};
 t.after(()=>delete window.MusicCoreHost);
 const provider=new SubsonicProvider(crypto.randomUUID(),(endpoint,params)=>connectionRequest('subsonic-request',{endpoint,params}));
 assert.equal((await provider.status()).file_count,2);
 denied=true;
 await assert.rejects(provider.status(),{status:401,message:'로그인 정보 오류'});
});

test('direct status distinguishes cached data, a fresh ping, lost access and cancellation',async()=>{
 const id=crypto.randomUUID(),calls=[];
 let scan=12,ping=true;
 const request=async(endpoint)=>{
  calls.push(endpoint);
  if(endpoint==='getScanStatus'&&typeof scan==='number')return {data:{scanStatus:{count:scan}},total:null};
  if(endpoint==='ping'&&ping===true)return {data:{},total:null};
  throw Object.assign(Error('fixture'),{status:endpoint==='getScanStatus'?scan.status:ping});
 };
 let api=createDirectApi(new SubsonicProvider(id,request));
 const status=signal=>api('/status','GET',undefined,{signal});
 assert.equal((await status()).direct_connection,'live');
 assert.deepEqual(calls.splice(0),['getScanStatus']);
 scan={status:503};ping=503;
 api=createDirectApi(new SubsonicProvider(id,request));
 const saved=await status();
 assert.equal(saved.direct_connection,'cached');
 assert.equal(saved.file_count,12);
 assert.deepEqual(calls.splice(0),['getScanStatus','ping']);
 ping=true;
 assert.equal((await status()).direct_connection,'live');
 ping=403;
 await assert.rejects(status(),{status:403});
 scan=14;
 const recovered=await status();
 assert.equal(recovered.direct_connection,'live');
 assert.equal(recovered.file_count,14);
 scan={status:503};ping=503;
 const abort=new AbortController();
 const provider=new SubsonicProvider(id,async()=>{abort.abort();throw Error('cancelled request');});
 await assert.rejects(provider.status(abort.signal),{name:'AbortError'});
});

test('direct status accepts ping-only servers and requires a previous successful reply to use cached mode',async()=>{
 let available=false;
 const id=crypto.randomUUID();
 const request=async(endpoint)=>{
  if(endpoint==='ping'&&available)return {data:{},total:null};
  throw Object.assign(Error('fixture'),{status:503});
 };
 let provider=new SubsonicProvider(id,request);
 await assert.rejects(provider.status(),{status:503});
 available=true;
 assert.equal((await provider.status()).direct_connection,'live');
 available=false;
 provider=new SubsonicProvider(id,request);
 assert.equal((await provider.status()).direct_connection,'cached');
});

test('direct connection probes serialize manual retries, ignore a hidden player and stop on cleanup',async t=>{
 globalThis.document=Object.assign(new EventTarget(),{hidden:true});
 t.after(()=>{delete globalThis.document;});
 const checks=[];
 let release;
 const monitor=startDirectConnectionMonitor(async(signal,manual)=>{
  checks.push({manual,signal});
  if(!manual)await new Promise(resolve=>{release=resolve;});
 });
 const tick=()=>new Promise(resolve=>setImmediate(resolve));
 try{
  window.dispatchEvent(new Event('online'));
  await tick();
  assert.equal(checks.length,0);
  document.hidden=false;
  document.dispatchEvent(new Event('visibilitychange'));
  await tick();
  assert.deepEqual(checks.map(c=>c.manual),[false]);
  window.dispatchEvent(new Event('online'));
  const retry=monitor.check(true);
  await tick();
  assert.equal(checks.length,1);
  release();
  await retry;
  assert.deepEqual(checks.map(c=>c.manual),[false,true]);
 }finally{release?.();monitor.stop();}
 window.dispatchEvent(new Event('online'));
 await monitor.check(true);
 assert.equal(checks.length,2);
 assert.ok(checks.every(c=>c.signal.aborted));
});

test('pending ordinary save reopens under the same account, retries remaining originals and discards only staging',async t=>{
 const original=navigator;Object.defineProperty(globalThis,'navigator',{value:{...original,locks:webLocks},configurable:true});
 t.after(()=>Object.defineProperty(globalThis,'navigator',{value:original,configurable:true}));
 const connection=crypto.randomUUID(),path='/player/offline';
 let failedOriginal='original',fail='bad',failureStatus=401;
 const request=async(endpoint,params)=>{
  assert.equal(endpoint,'getSong');
  return {data:{song:{id:params.id,title:params.id,size:3,sourceMediaTag:params.id==='bad'?failedOriginal:'original'}},total:1};
 };
 const provider=new SubsonicProvider(connection,request);
 const api=createDirectApi(provider),fetched=[];
 t.mock.method(globalThis,'fetch',async url=>{
  const id=new URL(url,'https://player.invalid').searchParams.get('id');fetched.push(id);
  return id===fail?new Response('',{status:failureStatus}):new Response(new Uint8Array([1,2,3]));
 });
 const keep=await api(path,'POST',{action:'save',id:'keep',name:'Shared',source:{asset_ids:['shared']}});
 const old=await api(path,'POST',{action:'save',id:'replace',name:'Earlier',source:{asset_ids:['shared','old']}});
 const save=()=>api(path,'POST',{action:'save',id:'replace',name:'Replacement',source:{asset_ids:['shared','new','new','bad']}});
 await assert.rejects(save(),{status:401,message:'로그인 정보와 보관 권한을 확인하세요.'});
 const changed=await api(path);
 assert.deepEqual(changed.plans,old.plans);
 assert.deepEqual([changed.pending_save.name,changed.pending_save.done,changed.pending_save.total],['Replacement',3,4]);
 assert.equal(changed.pending_save.status,'auth_required');
 assert.equal(changed.download.error,changed.pending_save.error);
 assert.equal(changed.trim_bytes,0);
 const id=changed.pending_save.id;
 const inspect=asset_id=>api(path,'POST',{action:'track-retention',asset_id});
 const {files:[retainedStage]}=await inspect('new');
 assert.deepEqual([retainedStage.state,retainedStage.stored_bytes],['complete',3]);
 assert.deepEqual(retainedStage.reasons,['partial_download']);
 assert.deepEqual(retainedStage.owners,[{plan_id:'replace',name:'Earlier',mode:'manual'}]);
 const {files:[unfinished]}=await inspect('bad');
 assert.deepEqual([unfinished.state,unfinished.stored_bytes],['missing',0]);
 assert.deepEqual(unfinished.reasons,['partial_download']);
 const reopened=createDirectApi(new SubsonicProvider(connection,request));
 assert.deepEqual((await reopened(path)).pending_save,changed.pending_save);
 assert.equal((await createDirectApi(new SubsonicProvider(crypto.randomUUID(),request))(path)).pending_save,null);
 await assert.rejects(reopened(path,'POST',{action:'discard-save',id:'outdated'}),/다시 확인/);
 await assert.rejects(reopened(path,'POST',{action:'remove',id:'keep',expected_updated:keep.plans[0].updated+1}),/다시 확인/);
 fail='';
 fetched.length=0;
 failedOriginal='different-revision';
 await assert.rejects(reopened(path,'POST',{action:'retry-save',id}),/원본 또는 보관 목록이 변경/);
 assert.deepEqual(fetched,[]);
 assert.deepEqual((await reopened(path)).plans,old.plans);
 failedOriginal='original';
 const repaired=await reopened(path,'POST',{action:'retry-save',id});
 assert.deepEqual(fetched,['bad']);
 assert.equal(repaired.pending_save,null);
 assert.deepEqual(repaired.plans.find(p=>p.id==='replace').trackIds.map((key,i,all)=>key===all[1]?'duplicate':i),
  [0,'duplicate','duplicate',3]);
 assert.deepEqual((await provider.store.savedTracks('replace')).map(track=>track.id),['shared','new','new','bad']);
 assert.deepEqual(repaired.plans.find(p=>p.id==='keep'),keep.plans[0]);

 // A different failed generation owns a new file; discarding it preserves
 // all published references and releases only that new original.
 fail='last';
 failureStatus=503;
 await assert.rejects(reopened(path,'POST',{action:'save',id:'discard',name:'Discard',source:{asset_ids:['shared','scratch','last']}}),/503/);
 const staged=await reopened(path);
 assert.equal(staged.pending_save.status,'partial');
 const discarded=await reopened(path,'POST',{action:'discard-save',id:staged.pending_save.id});
 assert.equal(discarded.pending_save,null);
 assert.deepEqual(discarded.plans,repaired.plans);
 assert.equal(staged.used_bytes-discarded.used_bytes,3);
});

test('independent stores atomically claim only one unfinished save for an account',async()=>{
 const scope=crypto.randomUUID(),one=new PlayerStore(scope),two=new PlayerStore(scope);
 const first={action:'save',name:'First',source:{asset_ids:['first']}},second={action:'save',name:'Second',source:{asset_ids:['second']}};
 const results=await Promise.allSettled([one.beginPendingSave(first),two.beginPendingSave(second)]);
 assert.equal(results.filter(row=>row.status==='fulfilled').length,1);
 assert.match(results.find(row=>row.status==='rejected').reason.message,/기존 보관 다운로드/);
 const winner=results.find(row=>row.status==='fulfilled').value;
 await one.bindPendingSaveTarget(winner.id);
 await one.preparePendingSave(winner.id,winner.name,2,['pinned','waiting'],'fixture-snapshot');
 await one.updatePendingSave(winner.id,'fixture interruption',1);
 await assert.rejects(two.beginPendingSave(second),/기존 보관 다운로드/);
 assert.deepEqual((await two.pendingSave()).request,winner.request);
 assert.deepEqual(await two.stagedMediaKeys(),['pinned','waiting']);
 assert.deepEqual(await two.pendingSaveSummary(),{id:winner.id,name:winner.name,total:2,done:1,error:'fixture interruption',status:'partial'});
 await assert.rejects(two.cancelPendingSave('different-generation'),/다시 확인/);
 await two.cancelPendingSave(winner.id);
 assert.equal(await one.pendingSave(),undefined);
});

test('unbound interrupted save needs explicit discard before selecting an account baseline',async()=>{
 const provider=new SubsonicProvider(crypto.randomUUID(),async()=>{throw Error('must not read network');});
 const api=createDirectApi(provider),path='/player/offline';
 const draft=await provider.store.beginPendingSave({action:'save',name:'Interrupted',source:{asset_ids:['song']}});
 await assert.rejects(api(path,'POST',{action:'retry-save',id:draft.id}),/원래 대상이 확인되지 않았습니다/);
 assert.equal((await api(path)).pending_save.id,draft.id);
 await api(path,'POST',{action:'discard-save',id:draft.id});
 assert.equal((await api(path)).pending_save,null);
});

test('local file retry rejects changed indexed mtime at the same path and size',async t=>{
 const path='/player/offline',scope=crypto.randomUUID();
 let mtime=1;
 const provider=new SubsonicProvider(scope,async(endpoint,params)=>{
  if(endpoint==='verifyOfflineFiles')return {data:{revisions:params.ids.map(id=>({id,size:4,mtime:id==='second'?mtime:1}))},total:null};
  assert.equal(endpoint,'getSong');
  return {data:{song:{id:params.id,title:params.id}},total:1};
 },'files');
 let interrupted=true;
 const remember=provider.store.saveNativeMedia.bind(provider.store);
 t.mock.method(provider.store,'saveNativeMedia',async(...args)=>{
  if(interrupted&&args[0].id==='second')throw Error('fixture interrupted');
  return remember(...args);
 });
 const api=createDirectApi(provider);
 await assert.rejects(api(path,'POST',{action:'save',name:'Local',source:{asset_ids:['first','second']}}),/interrupted/);
 const {pending_save:pending}=await api(path);
 assert.equal(pending.done,1);
 interrupted=false;mtime=2;
 const retry=()=>api(path,'POST',{action:'retry-save',id:pending.id});
 await assert.rejects(retry(),/원본 또는 보관 목록이 변경/);
 assert.deepEqual((await api(path)).plans,[]);
 mtime=1;
 const finished=await retry();
 assert.deepEqual(finished.plans[0].trackIds,['first','second']);
 assert.equal(finished.pending_save,null);
 const {files:[local]}=await api(path,'POST',{action:'track-retention',asset_id:'first',plan_id:finished.plans[0].id});
 assert.equal(local.state,'source_reference');
 assert.equal(local.stored_bytes,0);
 const unverified=await provider.store.beginPendingSave({action:'save',name:'Unverified',source:{asset_ids:['first']}});
 await provider.store.bindPendingSaveTarget(unverified.id);
 await assert.rejects(api(path,'POST',{action:'retry-save',id:unverified.id}),/원래 로컬 파일 버전/);
 assert.equal((await api(path)).pending_save.id,unverified.id);
});

test('smart selection bytes use the provider account index and the full capped result',async()=>{
 const provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{throw Error(endpoint);});
 const other=new SubsonicProvider(crypto.randomUUID(),async(endpoint)=>{throw Error(endpoint);});
 const put=async(owner,generation,tracks)=>{
  await owner.store.set('catalog-index',{generation,count:tracks.length,created:Date.now()});
  await owner.store.indexTracks(generation,tracks);
 };
 const song=(id,title,size,available=true)=>({...songTrack({id,title,size}),available});
 await put(provider,'scope-one',[song('a','Alpha','9007199254740993'),song('b','Beta',2),
  song('m','Before missing',999,false),song('c','Gamma',0),song('d','Omega','unknown')]);
 await put(other,'scope-two',[song('p','AAA private',123456)]);
 const api=createDirectApi(provider);
 const params={sort_by:'title',include_unavailable:false,offset:2,limit:1,selection_limit:3};
 const page=await api('/catalog/query','POST',params);
 assert.equal(provider.capabilities.catalog_selection_storage,true);
 assert.equal(page.total,4);
 assert.deepEqual(page.items.map(t=>t.id),['c']);
 assert.deepEqual(page.selection_storage,{selected_count:3,known_bytes:'9007199254740995',unknown_count:1});
 assert.deepEqual((await api('/catalog/query','POST',{...params,descending:true,selection_limit:2})).selection_storage,
  {selected_count:2,known_bytes:'0',unknown_count:2});
 await assert.rejects(()=>api('/catalog/query','POST',{...params,library_ids:['foreign']}),{status:403});
 await assert.rejects(()=>api('/catalog/query','POST',{...params,selection_limit:0}),{status:422});
});

test('retention evidence survives a quota refusal, isolates accounts, and bounds returned versions',async t=>{
 const scope=crypto.randomUUID(),path='/player/offline';
 const request=async(_endpoint,params)=>({data:{song:{id:params.id,title:params.id,size:3}},total:1});
 const provider=new SubsonicProvider(scope,request),api=createDirectApi(provider);
 t.mock.method(globalThis,'fetch',async()=>new Response(new Uint8Array([1,2,3])));
 const saved=(await api(path,'POST',{action:'save',name:'Manual',source:{asset_ids:['shared']}})).plans[0];
 await api(path,'POST',{action:'limit',bytes:3});
 await assert.rejects(api(path,'POST',{action:'save',name:'No space',source:{asset_ids:['extra']}}),/저장 한도/);
 const inspect=(asset_id,owner=api)=>owner(path,'POST',{action:'track-retention',asset_id});
 assert.deepEqual((await inspect('shared')).files[0].owners,[{plan_id:saved.id,name:'Manual',mode:'manual'}]);
 assert.deepEqual((await inspect('extra')).files[0],{stored_bytes:0,state:'missing',owners:[],reasons:['partial_download']});
 const alternate=createDirectApi(new SubsonicProvider(crypto.randomUUID(),request));
 await assert.rejects(inspect('shared',alternate),{status:404});
 await assert.rejects(inspect(''),{status:422});

 for(let i=0;i<102;i++)await provider.store.saveNativeMedia({id:'revisions',metadata:{}},3,'variant-'+i,{assetId:'revisions'});
 const bounded=await inspect('revisions');
 assert.equal(bounded.truncated,true);
 assert.equal(bounded.files.length,100);
 assert.ok(bounded.files.every(file=>file.owners.length===0));
});
