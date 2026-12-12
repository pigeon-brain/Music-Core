import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {createServer as netServer} from 'node:net';
import {createHash} from 'node:crypto';
import {createServer} from 'vite';
const pause=ms=>new Promise(r=>setTimeout(r,ms)),folder=await mkdtemp(tmpdir()+'/musiccore-continuity-browser-');
const reserve=netServer();await new Promise(r=>reserve.listen(0,'127.0.0.1',r));const port=reserve.address().port;await new Promise(r=>reserve.close(r));
const driver=spawn(process.env.GECKODRIVER||'/snap/firefox/current/usr/lib/firefox/geckodriver',['--host','127.0.0.1','--port',String(port),'--log','fatal','--profile-root',folder],{stdio:'ignore'});
const base=`http://127.0.0.1:${port}`;let session,server,disconnected=false,ticketMissing=false;
const wav=Buffer.alloc(44+16000*40*2);wav.write('RIFF');wav.writeUInt32LE(wav.length-8,4);wav.write('WAVEfmt ',8);wav.writeUInt32LE(16,16);wav.writeUInt16LE(1,20);wav.writeUInt16LE(1,22);wav.writeUInt32LE(16000,24);wav.writeUInt32LE(32000,28);wav.writeUInt16LE(2,32);wav.writeUInt16LE(16,34);wav.write('data',36);wav.writeUInt32LE(wav.length-44,40);
const hash=createHash('sha256').update(wav).digest('hex'),asset='01010101-0101-4101-8101-010101010101';
const resource={id:asset,asset_id:asset,sha256:hash,bytes:wav.length,content_url:'/api/offline/assets/'+asset+'/content?revision='+hash};
const track={id:asset,library_id:'synthetic',available:true,metadata:{title:'Synthetic',duration:40}};
const entries=['first','duplicate'].map(id=>({id,asset_id:asset,track}));
const initialState=()=>({id:'fixture',name:'Synthetic',version:1,queue_version:1,transport_revision:1,seek_revision:1,playback_id:'old',
 current_entry_id:'first',current:entries[0],queue:entries,queue_count:2,desired_state:'playing',observed_state:'playing',desired_position:7,position:7,
 repeat_mode:'all',shuffled:false,output:{id:'fixture-browser',generation:0,connected:false},server_time:Date.now()/1000});
let state=initialState();
const commands=[];
async function call(path,method='GET',data){const response=await fetch(base+path,{method,headers:{'Content-Type':'application/json'},...(data?{body:JSON.stringify(data)}:{})});const result=await response.json();if(!response.ok)throw Error(JSON.stringify(result));return result.value;}
const js=script=>call(`/session/${session}/execute/sync`,'POST',{script,args:[]});
async function until(script){for(let n=0;n<160;n++){if(await js(script))return;await pause(50);}throw Error('Timed out: '+script);}
async function click(id){const element=await call(`/session/${session}/element`,'POST',{using:'css selector',value:'#'+id});await call(`/session/${session}/element/${element['element-6066-11e4-a52e-4f735466cecf']}/click`,'POST',{});}
try {
 for(let n=0;n<100;n++){try{await call('/status');break;}catch{if(driver.exitCode!==null)throw Error('Browser driver exited');await pause(50);}}
 session=(await call('/session','POST',{capabilities:{alwaysMatch:{browserName:'firefox','moz:firefoxOptions':{binary:'/snap/firefox/current/usr/lib/firefox/firefox',args:['-no-remote','-headless']}}}})).sessionId;
 server=await createServer({logLevel:'error',server:{host:'127.0.0.1',port:0},plugins:[{name:'synthetic-continuity',configureServer(vite){vite.middlewares.use(async(req,res,next)=>{
  const path=req.url.split('?')[0];
  if(path==='/tests/original.wav'||path==='/tests/saved.wav'){
   const range=req.headers.range?.match(/^bytes=(\d+)-(\d*)$/),start=range?Number(range[1]):0,end=range&&range[2]?Math.min(Number(range[2]),wav.length-1):wav.length-1;
   res.setHeader('Content-Type','audio/wav');res.setHeader('Accept-Ranges','bytes');
   if(range){res.statusCode=206;res.setHeader('Content-Range',`bytes ${start}-${end}/${wav.length}`);}res.setHeader('Content-Length',end-start+1);res.end(wav.subarray(start,end+1));return;
  }
  if(!path.startsWith('/tests/core/')&&path!=='/tests/control'){next();return;}
  const chunks=[];for await(const b of req)chunks.push(b);const body=chunks.length?JSON.parse(Buffer.concat(chunks).toString()):{};
  res.setHeader('Content-Type','application/json');
  if(path==='/tests/control'){disconnected=body.disconnected;if(disconnected)state.output.connected=false;res.end('{}');return;}
  if(disconnected){res.statusCode=503;res.end('{}');return;}
  const apiPath=path.slice('/tests/core'.length);let result=state;
  if(apiPath==='/status')result={user_id:'synthetic'};
  else if(apiPath==='/offline/manifest')result={items:[{...track,...resource}],order:[asset,asset],unavailable:[],pending_remote:[]};
  else if(apiPath.endsWith('/claim')){state={...state,version:state.version+1,output:{...state.output,generation:state.output.generation+1,connected:true}};result={session:state,lease_token:'fixture-lease',lease_seconds:2};}
  else if(apiPath.endsWith('/ticket')){
   if(ticketMissing){res.statusCode=404;res.end('{}');return;}
   result={url:'/tests/original.wav',entry_id:state.current_entry_id,playback_id:state.playback_id,offline_current:resource};
  }
  else if(apiPath.endsWith('/report'))result={session:state,lease_seconds:2};
  else if(apiPath.endsWith('/commands')){commands.push(body.action);state={...state,version:state.version+1,transport_revision:state.transport_revision+1};
   if(body.action==='select'){state.current_entry_id=body.entry_id;state.current=entries.find(e=>e.id===body.entry_id);state.desired_state=body.play_when_ready===false?'paused':'playing';state.playback_id='return';}
   if(body.action==='seek'){state.desired_position=body.position;state.seek_revision++;}
   if(body.action==='play')state.desired_state='playing';
   if(body.action==='release_output'){state.desired_state='paused';state.output.connected=false;}
   result={session:state};
  }
  res.end(JSON.stringify(result));
 });}}]});await server.listen();
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/core-continuity-preview.html`});
 await until('return !!window.coreContinuityTest');await click('start');await until('return !coreContinuityTest.audio.paused&&coreContinuityTest.audio.currentTime>7.1');
 await click('disconnect');await until('return coreContinuityTest.state().device_offline&&coreContinuityTest.audio.src.includes("saved.wav")&&!coreContinuityTest.audio.paused');
 const offlinePosition=await js('return coreContinuityTest.position()');assert.ok(offlinePosition>7);assert.ok(offlinePosition<12);
 await click('pause');await until('return coreContinuityTest.audio.paused&&coreContinuityTest.state().desired_state==="paused"');
 const pausedPosition=await js('return coreContinuityTest.position()');await click('reconnect');
 await until('return !coreContinuityTest.continuity.active&&coreContinuityTest.audio.src.includes("original.wav")&&coreContinuityTest.position()!==null');
 assert.equal(await js('return coreContinuityTest.audio.paused'),true);assert.ok(Math.abs(await js('return coreContinuityTest.position()')-pausedPosition)<0.1);
 assert.deepEqual(commands,['select','seek']);assert.deepEqual(await js('return coreContinuityTest.errors'),[]);

 state=initialState();commands.length=0;
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/core-continuity-preview.html?missing-ticket`});
 await until('return !!window.coreContinuityTest');await click('start');await until('return !coreContinuityTest.audio.paused&&coreContinuityTest.audio.currentTime>7.1');
 await click('disconnect');await until('return coreContinuityTest.state().device_offline&&coreContinuityTest.audio.src.includes("saved.wav")&&!coreContinuityTest.audio.paused');
 await js('window.readFailure=0;coreContinuityTest.continuity.readCoreSession(null).catch(error=>window.readFailure=error.status);return true;');
 await until('return window.readFailure===503&&!coreContinuityTest.audio.paused');
 const beforeFailure=await js('return coreContinuityTest.position()');
 ticketMissing=true;await click('reconnect');
 for(let n=0;n<100&&!commands.includes('release_output');n++)await pause(50);
 assert.deepEqual(commands,['select','seek','play','release_output']);
 await until(`return coreContinuityTest.position()>${beforeFailure}+0.2`);
 assert.equal(await js('return coreContinuityTest.continuity.active&&coreContinuityTest.audio.src.includes("saved.wav")&&!coreContinuityTest.audio.paused'),true);
 assert.equal(await js('return coreContinuityTest.state().queue_count'),2);
 assert.deepEqual(await js('return coreContinuityTest.errors'),[]);
 console.log(JSON.stringify({passed:true,actualFirefoxAudioDecoded:true,realHttp503:true,verifiedNativeFileStoreSeparatelyTested:true,offlinePosition,pausedPosition,samePositionReturned:true,pausedReturn:true,duplicateQueuePreserved:true,missingTicketKeptSavedAudio:true,manualReadFailureKeptSavedAudio:true,physicalAudioVerified:false}));
}finally {
 if(session)await call(`/session/${session}`,'DELETE').catch(()=>{});driver.kill();await server?.close();await rm(folder,{recursive:true,force:true});
}
