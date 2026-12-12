import assert from 'node:assert/strict';
import {execFile,spawn} from 'node:child_process';
import {createHash,randomUUID} from 'node:crypto';
import {once} from 'node:events';
import {constants} from 'node:fs';
import {access,mkdir,mkdtemp,readFile,rename,rm,stat,utimes,writeFile} from 'node:fs/promises';
import {createServer} from 'node:net';
import {tmpdir} from 'node:os';
import {isAbsolute,join} from 'node:path';
import {promisify} from 'node:util';
import {build} from 'esbuild';
import 'fake-indexeddb/auto';
import sources from '../../platforms/desktop/source-client.cjs';
import directMedia from '../../platforms/desktop/direct-media.cjs';

const {JELLYFIN_BINARY:binary,JELLYFIN_FFMPEG:ffmpeg}=process.env;
for(const path of [binary,ffmpeg]){
 assert.ok(path&&isAbsolute(path),'Set JELLYFIN_BINARY and JELLYFIN_FFMPEG to absolute executable paths.');
 await access(path,constants.X_OK);
}
const run=promisify(execFile),wait=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const digest=bytes=>createHash('sha256').update(bytes).digest('hex');
async function until(check,message){
 for(let attempt=0;attempt<180;attempt++){
  const result=await check();
  if(result)return result;
  await wait(100);
 }
 throw Error(message);
}

const folder=await mkdtemp(join(process.env.JELLYFIN_TEST_TMPDIR??tmpdir(),'musiccore-jellyfin-offline-'));
const music=join(folder,'music'),config=join(folder,'config');
let server,exited;
try{
 await Promise.all([mkdir(music),mkdir(config)]);
 const fileA=join(music,'Fixture-A.wav'),fileB=join(music,'Fixture-B.wav');
 const writeAudio=async(file,title,seconds,frequency)=>{
  await run(ffmpeg,['-hide_banner','-loglevel','error','-y','-f','lavfi','-i',
   'sine=frequency='+frequency+':sample_rate=8000:duration='+seconds,'-c:a','pcm_s16le',
   '-metadata','title='+title,'-metadata','artist=Fixture Artist','-metadata','album=Fixture Album',file]);
  return readFile(file);
 };
 const [originalA,originalB]=await Promise.all([writeAudio(fileA,'Fixture-A',3,330),writeAudio(fileB,'Fixture-B',3,440)]);
 const reservation=createServer();reservation.listen(0,'127.0.0.1');await once(reservation,'listening');
 const {port}=reservation.address();await new Promise(resolve=>reservation.close(resolve));
 await writeFile(join(config,'network.xml'),'<NetworkConfiguration><InternalHttpPort>'+port+'</InternalHttpPort>'+
  '<PublicHttpPort>'+port+'</PublicHttpPort><AutoDiscovery>false</AutoDiscovery><EnableRemoteAccess>false</EnableRemoteAccess>'+
  '<EnableIPv4>true</EnableIPv4><EnableIPv6>false</EnableIPv6><LocalNetworkAddresses><string>127.0.0.1</string></LocalNetworkAddresses></NetworkConfiguration>');
 const env=Object.fromEntries(Object.entries(process.env).filter(([key])=>!/^(JELLYFIN_|ASPNETCORE_|DOTNET_)/.test(key)));
 const base='http://127.0.0.1:'+port,scope='fixture-jellyfin',device=randomUUID();
 let token,listenLine=false;
 server=spawn(binary,['--datadir',join(folder,'data'),'--configdir',config,'--cachedir',join(folder,'cache'),'--logdir',join(folder,'logs'),
  '--ffmpeg',ffmpeg,'--nowebclient','--nonetchange'],{cwd:folder,env,stdio:['ignore','pipe','ignore']});
 let tail='';
 server.stdout.setEncoding('utf8');
 server.stdout.on('data',chunk=>{
  tail=(tail+chunk).slice(-6000);
  if(tail.includes('Kestrel is listening on 127.0.0.1'))listenLine=true;
 });
 exited=once(server,'exit');
 const authorization='MediaBrowser Client="Music Core fixture", Device="Offline fixture", DeviceId="'+device+'", Version="0.5.0"';
 async function rest(path,{method='GET',query,body,status}={}){
  const address=new URL(base+path);
  for(const [key,value] of Object.entries(query??{}))address.searchParams.set(key,String(value));
  const headers=new Headers({'X-Emby-Authorization':authorization});
  if(token)headers.set('X-Emby-Token',token);
  if(body)headers.set('Content-Type','application/json');
  const response=await fetch(address,{method,headers,...(body?{body:JSON.stringify(body)}:{}),signal:AbortSignal.timeout(10000)});
  if(status!==undefined)assert.equal(response.status,status,method+' '+path);
  else assert.ok(response.ok,method+' '+path+' returned HTTP '+response.status);
  return response.status===204?null:await response.json();
 }
 await until(async()=>{
  if(server.exitCode!==null)throw Error('Jellyfin exited before listening.');
  try{return await rest('/System/Info/Public');}catch{return null;}
 },'Jellyfin did not become ready.');
 await until(async()=>{
  try{return await rest('/Startup/User');}
  catch(error){if(error instanceof TypeError||String(error).includes('HTTP 503'))return false;throw error;}
 },'Jellyfin startup API did not become ready.');
 const username='fixture',password=randomUUID()+randomUUID();
 await rest('/Startup/User',{method:'POST',body:{Name:username,Password:password},status:204});
 await rest('/Startup/RemoteAccess',{method:'POST',body:{EnableRemoteAccess:false,EnableAutomaticPortMapping:false},status:204});
 await rest('/Startup/Complete',{method:'POST',status:204});
 const auth=await rest('/Users/AuthenticateByName',{method:'POST',body:{Username:username,Pw:password}});
 token=auth.AccessToken;const uid=auth.User.Id;assert.ok(token&&uid);
 assert.equal(listenLine,true,'Jellyfin did not report a loopback listener');
 const info=await rest('/System/Info');
 await rest('/Library/VirtualFolders',{method:'POST',query:{name:'Offline fixture',collectionType:'music',paths:music,refreshLibrary:true},
  body:{LibraryOptions:{EnableInternetProviders:false,EnableRealtimeMonitor:false}},status:204});
 const fields='Genres,MediaSources,MediaStreams,DateCreated,Path,ChildCount,RecursiveItemCount';
 const listSongs=()=>rest('/Items',{query:{UserId:uid,IncludeItemTypes:'Audio',Recursive:true,Fields:fields}});
 const songs=await until(async()=>{
  const response=await listSongs();return response.Items.length===2?response.Items:null;
 },'Jellyfin did not scan both fixture WAV files.');
 const songA=songs.find(song=>song.Name==='Fixture-A'),songB=songs.find(song=>song.Name==='Fixture-B');
 assert.ok(songA&&songB);
 const desiredOrder=[songB.Id,songA.Id,songB.Id];
 const playlist=await rest('/Playlists',{method:'POST',body:{Name:'Offline check',Ids:desiredOrder,UserId:uid,MediaType:'Audio',IsPublic:false}});
 assert.ok(playlist.Id);
 const item={id:scope,kind:'jellyfin',url:base};
 const compiled=await build({stdin:{contents:"export {SubsonicProvider} from './src/api/musicProvider';export {createDirectApi} from './src/api/directApi';export {createSourceRequest} from './src/api/sourceProtocol';",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
 const {createSourceRequest,SubsonicProvider,createDirectApi}=await import('data:text/javascript;base64,'+Buffer.from(compiled.outputFiles[0].contents).toString('base64'));
 const listPath='/Playlists/'+playlist.Id+'/Items';
 let truncate=false;
 const request=createSourceRequest('jellyfin',{userId:uid},async(spec,signal)=>{
  const value=await sources.request(item,token,spec,{signal});
  if(!truncate||spec.path!==listPath)return value;
  return {...value,Items:spec.query.StartIndex===0?value.Items.slice(0,1):[]};
 });
 const actual=await rest(listPath,{query:{UserId:uid,Fields:fields}});
 const order=actual.Items.map(track=>track.Id);
 assert.deepEqual(order,[songB.Id,songA.Id],'Jellyfin creates one entry per song in the initial request');
 assert.ok((await request('getPlaylists')).data.playlists.playlist.some(row=>row.id===playlist.Id));
 async function playlistSongs(){
  const {entry,songCount}=(await request('getPlaylist',{id:playlist.Id})).data.playlist;
  assert.equal(songCount,order.length);assert.deepEqual(entry.map(track=>track.id),order);
  return entry;
 }
 const [firstB,firstA]=await playlistSongs();
 assert.equal(firstA.size,originalA.length);assert.equal(firstB.size,originalB.length);
 assert.ok(firstA.sourceMediaTag&&firstB.sourceMediaTag);
 const scanTask=async()=>(await rest('/ScheduledTasks')).find(task=>task.Key==='RefreshLibrary');
 async function scan(){
  const prior=(await scanTask()).LastExecutionResult?.EndTimeUtc;
  await rest('/Library/Refresh',{method:'POST',status:204});
  await until(async()=>{
   const task=await scanTask();
   return task.State==='Idle'&&task.LastExecutionResult?.Status==='Completed'&&task.LastExecutionResult.EndTimeUtc!==prior;
  },'Jellyfin did not finish a new library scan.');
 }

 const native=new directMedia.DirectMedia(join(folder,'player')),downloads=[];
 const net={fetch:async(address,options)=>{
  const url=new URL(address);
  assert.equal(url.origin,base);assert.equal(url.searchParams.get('static'),'true');assert.equal(options.cache,'no-store');
  const track=/^\/Audio\/([^/]+)\/stream$/.exec(url.pathname);assert.ok(track);
  const response=await fetch(address,options);
  downloads.push({id:track[1],status:response.status,type:response.headers.get('content-type')});
  return response;
 }};
 globalThis.window=new EventTarget();
 globalThis.document={hidden:false};globalThis.location={hostname:'localhost'};
 window.MusicCoreHost={request:async(action,body)=>{
  assert.equal(body.connection_id,scope);
  if(action==='media-download')return native.download(item,token,body.id,body.max_bytes,net,body.spec,
   {cacheKey:body.cache_key,expectedBytes:body.expected_bytes});
  if(action==='media-ticket')return {url:await native.ticket(scope,body.id)};
  if(action==='media-prune')return {removed:await native.prune(scope,body.ids)};
  throw Error('Unexpected native action: '+action);
 }};
 let api=createDirectApi(new SubsonicProvider(scope,request,'jellyfin'));
 const path='/player/offline';
 const {plans:[initial]}=await api(path,'POST',{action:'save',name:'Fixture',source:{playlist_id:playlist.Id}});
 assert.equal(initial.bytes,originalA.length+originalB.length);
 const refresh=()=>api(path,'POST',{action:'refresh',id:initial.id});
 const play=async(index=0,expected=order)=>{
  const session=await api('/playback/current');
  const endpoint='/playback/sessions/'+session.id;
  const result=await api(endpoint+'/commands','POST',{action:'replace',expected_version:session.version,command_id:randomUUID(),
   start_index:index,source:{offline_plan_id:initial.id}});
  assert.deepEqual(result.session.queue.map(entry=>entry.asset_id),expected);
 };
 const ticketBytes=async()=>{
  const session=await api('/playback/current'),endpoint='/playback/sessions/'+session.id;
  const ticket=await api(endpoint+'/output/ticket','POST',{context:'local'});
  const address=new URL(ticket.url,'http://fixture.invalid');
  assert.equal(address.searchParams.get('offline'),'1');
  const response=await native.response(scope,address.searchParams.get('id'),new Request(address));
  assert.equal(response.status,200);
  return Buffer.from(await response.arrayBuffer());
 };
 await play(1);assert.equal(digest(await ticketBytes()),digest(originalA));
 truncate=true;
 try{await assert.rejects(refresh(),/전체 재생목록/);}finally{truncate=false;}
 assert.deepEqual((await api(path)).plans,[initial]);

 const largerA=await writeAudio(fileA,'Fixture-A',5,550);
 await utimes(fileA,new Date(),new Date(Date.now()+2000));await scan();
 assert.equal((await playlistSongs())[1].size,largerA.length);
 const {plans:[larger]}=await refresh();
 assert.equal(larger.trackIds[0],initial.trackIds[0]);
 assert.notEqual(larger.trackIds[1],initial.trackIds[1]);
 assert.equal(digest(await ticketBytes()),digest(originalA));
 await play(1);assert.equal(digest(await ticketBytes()),digest(largerA));

 const replacementB=await writeAudio(fileB,'Fixture-B',3,660);
 assert.equal(replacementB.length,originalB.length);
 await utimes(fileB,new Date(),new Date(Date.now()+4000));await scan();
 const [taggedB]=await playlistSongs();
 assert.notEqual(taggedB.sourceMediaTag,firstB.sourceMediaTag);
 await api(path,'POST',{action:'auto-setting',id:initial.id,mode:'online'});
 await api(path,'POST',{action:'auto-refresh'});
 const {plans:[tagged]}=await api(path);
 assert.notEqual(tagged.trackIds[0],larger.trackIds[0]);
 assert.equal(tagged.trackIds[1],larger.trackIds[1]);
 await play();assert.equal(digest(await ticketBytes()),digest(replacementB));

 const mtime=(await stat(fileB)).mtime;
 const hiddenB=await writeAudio(fileB,'Fixture-B',3,770);
 assert.equal(hiddenB.length,replacementB.length);
 await utimes(fileB,mtime,mtime);await scan();
 assert.equal((await playlistSongs())[0].sourceMediaTag,taggedB.sourceMediaTag);
 const {plans:[same]}=await refresh();
 assert.deepEqual(same.trackIds,tagged.trackIds);
 assert.equal(digest(await ticketBytes()),digest(replacementB));
 const held=join(folder,'temporarily-missing.wav');
 await rename(fileA,held);
 const beforeFailure=downloads.length;
 try{
  await assert.rejects(api(path,'POST',{action:'redownload',id:initial.id}),/원본 다운로드 실패|원본 대신 오류 문서/);
 }finally{await rename(held,fileA);}
 const failure=downloads.slice(beforeFailure);
 assert.deepEqual(failure.map(row=>row.id),order);
 assert.equal(failure[0].status,200);
 const waiting=await api(path);
 assert.ok(waiting.plans[0].redownloadId);
 assert.deepEqual(waiting.plans[0].trackIds,same.trackIds);
 assert.equal(digest(await ticketBytes()),digest(replacementB));
 api=createDirectApi(new SubsonicProvider(scope,request,'jellyfin'));
 const beforeRetry=downloads.length;
 const {plans:[complete]}=await api(path,'POST',{action:'redownload',id:initial.id,expected_updated:waiting.plans[0].updated,
  expected_redownload_id:waiting.plans[0].redownloadId});
 assert.equal(complete.redownloadId,undefined);
 assert.deepEqual(downloads.slice(beforeRetry).map(row=>row.id),[songA.Id]);
 await play();assert.equal(digest(await ticketBytes()),digest(hiddenB));
 const beforeMove=downloads.length;
 const currentRows=(await rest(listPath,{query:{UserId:uid,Fields:fields}})).Items;
 const occurrence=currentRows[1].PlaylistItemId;assert.ok(occurrence);
 await rest(listPath+'/'+occurrence+'/Move/0',{method:'POST',status:204});
 const moved=[songA.Id,songB.Id];
 assert.deepEqual((await request('getPlaylist',{id:playlist.Id})).data.playlist.entry.map(track=>track.id),moved);
 await refresh();
 assert.deepEqual((await api('/playback/current')).queue.map(entry=>entry.asset_id),order);
 await play(1,moved);assert.equal(digest(await ticketBytes()),digest(hiddenB));
 assert.equal(downloads.length,beforeMove);
 console.log(JSON.stringify({provider:'Jellyfin',version:info.Version,serverPlaylistOrder:[firstB.title,firstA.title],
  stableSongIds:true,truncatedPageRejected:true,oldBytesPreservedDuringPlayback:true,detectedSizeChange:true,
  detectedSameLengthEtagChange:true,verifiedSameLengthSameEtagReplacement:true,
  missingOriginalStatus:failure[1].status,retriedDownloads:1,totalDownloads:downloads.length,reorderedWithoutDownloading:true}));
}finally{
 try{
  if(server&&exited){
   server.kill();
   const killed=await Promise.race([exited.then(()=>true),wait(3000).then(()=>false)]);
   if(!killed){server.kill('SIGKILL');await exited;}
  }
 }finally{await rm(folder,{recursive:true,force:true});}
}
