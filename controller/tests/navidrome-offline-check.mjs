import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {createHash,randomUUID} from 'node:crypto';
import {once} from 'node:events';
import {constants} from 'node:fs';
import {access,mkdir,mkdtemp,rename,rm,utimes,writeFile} from 'node:fs/promises';
import {createServer} from 'node:net';
import {tmpdir} from 'node:os';
import {isAbsolute,join} from 'node:path';
import {build} from 'esbuild';
import 'fake-indexeddb/auto';
import client from '../../platforms/desktop/subsonic-client.cjs';
import directMedia from '../../platforms/desktop/direct-media.cjs';

const binary=process.env.NAVIDROME_BINARY;
assert.ok(binary&&isAbsolute(binary),'Set NAVIDROME_BINARY to a verified Navidrome executable.');
await access(binary,constants.X_OK);
const wait=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const digest=bytes=>createHash('sha256').update(bytes).digest('hex');

function wav(seconds,frequency){
 const pcm=8000*seconds*2,bytes=Buffer.alloc(44+pcm);
 bytes.write('RIFF');bytes.writeUInt32LE(bytes.length-8,4);bytes.write('WAVEfmt ',8);
 bytes.writeUInt32LE(16,16);bytes.writeUInt16LE(1,20);bytes.writeUInt16LE(1,22);
 bytes.writeUInt32LE(8000,24);bytes.writeUInt32LE(16000,28);bytes.writeUInt16LE(2,32);bytes.writeUInt16LE(16,34);
 bytes.write('data',36);bytes.writeUInt32LE(pcm,40);
 for(let i=0;i<pcm/2;i++)bytes.writeInt16LE(Math.round(Math.sin(i*frequency*2*Math.PI/8000)*2000),44+i*2);
 return bytes;
}
async function until(check,message){
 for(let attempt=0;attempt<120;attempt++){
  const result=await check();
  if(result)return result;
  await wait(100);
 }
 throw Error(message);
}
async function buildController(){
 const compiled=await build({stdin:{contents:"export {SubsonicProvider} from './src/api/musicProvider';export {createDirectApi} from './src/api/directApi';",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
 return import('data:text/javascript;base64,'+Buffer.from(compiled.outputFiles[0].contents).toString('base64'));
}

const folder=await mkdtemp(join(tmpdir(),'musiccore-navidrome-offline-'));
const music=join(folder,'music'),data=join(folder,'data');
let server,exited;
try{
 await Promise.all([mkdir(music),mkdir(data)]);
 const originalA=wav(3,330),originalB=wav(3,440),largerA=wav(5,550),replacementB=wav(3,660);
 const fileA=join(music,'Fixture-A.wav'),fileB=join(music,'Fixture-B.wav');
 await Promise.all([writeFile(fileA,originalA),writeFile(fileB,originalB)]);
 const reservation=createServer();
 reservation.listen(0,'127.0.0.1');await once(reservation,'listening');
 const {port}=reservation.address();await new Promise(resolve=>reservation.close(resolve));
 const url='http://127.0.0.1:'+port,scope='fixture-navidrome',username='fixture';
 const password=randomUUID()+randomUUID();
 const env=Object.fromEntries(Object.entries(process.env).filter(([key])=>!key.startsWith('ND_')));
 Object.assign(env,{ND_ENABLEEXTERNALSERVICES:'false',ND_ENABLEINSIGHTSCOLLECTOR:'false',ND_ENABLEARTWORKPRECACHE:'false',
  ND_SCANNER_SCHEDULE:'0',ND_SCANNER_WATCHERWAIT:'0',ND_ENABLEDOWNLOADS:'true'});
 server=spawn(binary,['--address','127.0.0.1','--port',String(port),'--datafolder',data,'--musicfolder',music,'--loglevel','error','--nobanner'],
  {cwd:folder,env,stdio:'ignore'});
 exited=once(server,'exit');
 await until(async()=>{
  if(server.exitCode!==null)throw Error('Navidrome exited before listening.');
  try{return (await fetch(url+'/ping',{signal:AbortSignal.timeout(1000)})).ok;}catch{return false;}
 },'Navidrome did not become ready.');
 const bootstrap=await fetch(url+'/auth/createAdmin',{method:'POST',headers:{'Content-Type':'application/json'},
  body:JSON.stringify({username,password}),signal:AbortSignal.timeout(10000)});
 assert.equal(bootstrap.status,200,'Fixture administrator could not be initialized');
 await bootstrap.body?.cancel();

 const item={id:scope,kind:'subsonic',url,username,auth:'password'};
 const request=(endpoint,params)=>client.jsonRequest(item,password,endpoint,params);
 const songs=await until(async()=>{
  const found=(await request('search3',{query:'',artistCount:0,albumCount:0,songCount:5})).data.searchResult3.song??[];
  return found.length===2?found:false;
 },'Navidrome did not scan both fixture WAV files.');
 const songA=songs.find(song=>song.title==='Fixture-A'),songB=songs.find(song=>song.title==='Fixture-B');
 assert.ok(songA&&songB);
 assert.equal(songA.size,originalA.length);assert.equal(songB.size,originalB.length);
 await request('createPlaylist',{name:'Offline check',songId:[songA.id,songB.id,songA.id]});
 const list=(await request('getPlaylists')).data.playlists.playlist.find(row=>row.name==='Offline check');
 assert.ok(list);
 const publishedOrder=[songA.id,songB.id,songA.id];
 const readPlaylist=async()=>{
  const playlist=(await request('getPlaylist',{id:list.id})).data.playlist;
  assert.deepEqual(playlist.entry.map(song=>song.id),publishedOrder);
  return playlist.entry;
 };
 await readPlaylist();
 async function scan(){
  const before=(await request('getScanStatus')).data.scanStatus.lastScan;
  // Scan administration is only needed inside the disposable server fixture.
  const address=client.requestURL(item,password,'ping',{fullScan:true});
  address.pathname=address.pathname.replace(/ping\.view$/,'startScan.view');
  const response=await fetch(address,{signal:AbortSignal.timeout(10000)});
  assert.equal(response.status,200);
  assert.equal((await response.json())['subsonic-response'].status,'ok');
  await until(async()=>{
   const status=(await request('getScanStatus')).data.scanStatus;
   return !status.scanning&&!status.error&&status.lastScan!==before;
  },'Navidrome did not finish a new scan.');
 }

 const {SubsonicProvider,createDirectApi}=await buildController();
 const native=new directMedia.DirectMedia(join(folder,'player'));
 const downloaded=[];
 const net={fetch:async(address,options)=>{
  const requestURL=new URL(address);
  assert.equal(requestURL.origin,url);assert.equal(requestURL.pathname,'/rest/download.view');
  assert.equal(requestURL.searchParams.get('format'),'raw');assert.equal(options.cache,'no-store');
  const result=await fetch(address,options);
  downloaded.push({id:requestURL.searchParams.get('id'),status:result.status,type:result.headers.get('content-type')});
  return result;
 }};
 globalThis.window=new EventTarget();
 window.MusicCoreHost={request:async(action,body)=>{
  assert.equal(body.connection_id,scope);
  if(action==='media-download')return native.download(item,password,body.id,body.max_bytes,net,body.spec,
   {cacheKey:body.cache_key,expectedBytes:body.expected_bytes});
  if(action==='media-ticket')return {url:await native.ticket(scope,body.id)};
  if(action==='media-prune')return {removed:await native.prune(scope,body.ids)};
  throw Error('Unexpected native action: '+action);
 }};
 let api=createDirectApi(new SubsonicProvider(scope,request));
 const path='/player/offline';
 const {plans:[initial]}=await api(path,'POST',{action:'save',name:'Fixture',source:{playlist_id:list.id}});
 assert.equal(initial.trackIds.length,3);
 assert.equal(initial.trackIds[0],initial.trackIds[2]);
 assert.equal(initial.bytes,originalA.length+originalB.length);
 const command=async(action,body)=>{
  const session=await api('/playback/current');
  const endpoint='/playback/sessions/'+session.id;
  return api(endpoint+'/commands','POST',{action,expected_version:session.version,command_id:randomUUID(),...body});
 };
 const play=(index=0)=>command('replace',{start_index:index,source:{offline_plan_id:initial.id}});
 const ticketBytes=async(range)=>{
  const session=await api('/playback/current');
  const ticket=await api('/playback/sessions/'+session.id+'/output/ticket','POST',{context:'local'});
  const address=new URL(ticket.url,'http://fixture.invalid');
  assert.equal(address.searchParams.get('offline'),'1');
  const response=await native.response(scope,address.searchParams.get('id'),new Request(address,range?{headers:{Range:range}}:undefined));
  assert.equal(response.status,range?206:200);
  return Buffer.from(await response.arrayBuffer());
 };
 await play();assert.equal(digest(await ticketBytes()),digest(originalA));

 await writeFile(fileA,largerA);
 await utimes(fileA,new Date(),new Date(Date.now()+2000));
 await scan();
 assert.equal((await readPlaylist())[0].size,largerA.length);
 const {plans:[larger]}=await api(path,'POST',{action:'refresh',id:initial.id});
 assert.notEqual(larger.trackIds[0],initial.trackIds[0]);
 assert.equal(larger.trackIds[1],initial.trackIds[1]);
 assert.equal(digest(await ticketBytes()),digest(originalA));
 await play();assert.equal(digest(await ticketBytes()),digest(largerA));

 await writeFile(fileB,replacementB);
 await utimes(fileB,new Date(),new Date(Date.now()+4000));
 await scan();
 assert.equal((await readPlaylist())[1].size,replacementB.length);
 const {plans:[sameLength]}=await api(path,'POST',{action:'refresh',id:initial.id});
 assert.deepEqual(sameLength.trackIds,larger.trackIds);
 await play(1);assert.equal(digest(await ticketBytes()),digest(originalB));

 const held=join(folder,'temporarily-missing.wav');
 // Keep the catalog row present while the physical original is unavailable.
 await rename(fileB,held);
 const beforeFailure=downloaded.length;
 try{
  await assert.rejects(api(path,'POST',{action:'redownload',id:initial.id}),/원본 대신 오류 문서/);
 }finally{await rename(held,fileB);}
 const failure=downloaded.slice(beforeFailure);
 assert.deepEqual(failure.map(row=>row.id),[songA.id,songB.id]);
 assert.equal(failure[0].status,200);
 assert.equal(failure[1].status,200);
 assert.match(failure[1].type,/^application\/json\b/);
 const waiting=await api(path);
 assert.ok(waiting.plans[0].redownloadId);
 assert.deepEqual(waiting.plans[0].trackIds,sameLength.trackIds);
 assert.equal(digest(await ticketBytes()),digest(originalB));

 api=createDirectApi(new SubsonicProvider(scope,request));
 const beforeRetry=downloaded.length;
 const {plans:[complete]}=await api(path,'POST',{action:'redownload',id:initial.id,
  expected_updated:waiting.plans[0].updated,expected_redownload_id:waiting.plans[0].redownloadId});
 assert.deepEqual(downloaded.slice(beforeRetry).map(({id,status})=>({id,status})),[{id:songB.id,status:200}]);
 assert.equal(complete.redownloadId,undefined);
 assert.equal(complete.trackIds[0],complete.trackIds[2]);
 const chosen=await play(1);
 assert.deepEqual(chosen.session.queue.map(entry=>entry.asset_id),publishedOrder);
 assert.equal(digest(await ticketBytes()),digest(replacementB));
 assert.deepEqual(await ticketBytes('bytes=44-75'),replacementB.subarray(44,76));
 console.log(JSON.stringify({provider:'Navidrome',version:(await request('ping')).data.serverVersion,
  stableSongIds:true,duplicateOccurrences:3,oldBytesPreservedDuringPlayback:true,detectedSizeChange:true,
  sameLengthReplacement:true,missingOriginalStatus:failure[1].status,missingOriginalContentType:failure[1].type,
  retriedDownloads:1,totalDownloads:downloaded.length,offlineRangeBytes:32}));
}finally{
 try{
  if(server&&exited){
   server.kill();
   const killed=await Promise.race([exited.then(()=>true),wait(3000).then(()=>false)]);
   if(!killed){server.kill('SIGKILL');await exited;}
  }
 }finally{await rm(folder,{recursive:true,force:true});}
}
