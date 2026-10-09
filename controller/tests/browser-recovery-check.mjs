import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {createServer as netServer} from 'node:net';
import {createServer} from 'vite';
const pause=ms=>new Promise(r=>setTimeout(r,ms));
const folder=await mkdtemp(tmpdir()+'/musiccore-player-recovery-');
const reserve=netServer();await new Promise(r=>reserve.listen(0,'127.0.0.1',r));const port=reserve.address().port;await new Promise(r=>reserve.close(r));
const driver=spawn(process.env.GECKODRIVER||'/snap/firefox/current/usr/lib/firefox/geckodriver',['--host','127.0.0.1','--port',String(port),'--log','fatal','--profile-root',folder],{stdio:'ignore'});
const base=`http://127.0.0.1:${port}`;let session,server,ticketRequests=0;
const wav=Buffer.alloc(44+16000*40*2);wav.write('RIFF');wav.writeUInt32LE(wav.length-8,4);wav.write('WAVEfmt ',8);wav.writeUInt32LE(16,16);wav.writeUInt16LE(1,20);wav.writeUInt16LE(1,22);wav.writeUInt32LE(16000,24);wav.writeUInt32LE(32000,28);wav.writeUInt16LE(2,32);wav.writeUInt16LE(16,34);wav.write('data',36);wav.writeUInt32LE(wav.length-44,40);
async function call(path,method='GET',data){const response=await fetch(base+path,{method,headers:{'Content-Type':'application/json'},...(data?{body:JSON.stringify(data)}:{})});const result=await response.json();if(!response.ok)throw Error(JSON.stringify(result));return result.value;}
async function js(script){return call(`/session/${session}/execute/sync`,'POST',{script,args:[]});}
async function until(script){for(let n=0;n<120;n++){if(await js(script))return;await pause(50);}throw Error('Timed out: '+script);}
try{
 for(let n=0;n<100;n++){try{await call('/status');break;}catch{if(driver.exitCode!==null)throw Error('Browser driver exited');await pause(50);}}
 session=(await call('/session','POST',{capabilities:{alwaysMatch:{browserName:'firefox','moz:firefoxOptions':{binary:'/snap/firefox/current/usr/lib/firefox/firefox',args:['-no-remote','-headless']}}}})).sessionId;
 server=await createServer({logLevel:'error',server:{host:'127.0.0.1',port:0},plugins:[{name:'synthetic-recovery-http',configureServer(vite){vite.middlewares.use((req,res,next)=>{
  if(req.url==='/tests/recovery-ticket'){res.statusCode=++ticketRequests===1?503:200;res.end('{}');return;}
  if(req.url==='/tests/recovery-audio.wav'){
    res.setHeader('Content-Type','audio/wav');res.setHeader('Accept-Ranges','bytes');
    const range=req.headers.range?.match(/^bytes=(\d+)-(\d*)$/);
    const start=range?Number(range[1]):0,end=range&&range[2]?Math.min(Number(range[2]),wav.length-1):wav.length-1;
    if(start>=wav.length||end<start){res.statusCode=416;res.setHeader('Content-Range',`bytes */${wav.length}`);res.end();return;}
    if(range){res.statusCode=206;res.setHeader('Content-Range',`bytes ${start}-${end}/${wav.length}`);}
    res.setHeader('Content-Length',end-start+1);res.end(wav.subarray(start,end+1));return;
  }
  next();
 });}}]});await server.listen();
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/browser-recovery-preview.html`});
 await until('return !!window.browserRecoveryTest');
 const button=await call(`/session/${session}/element`,'POST',{using:'css selector',value:'#start'});
 await call(`/session/${session}/element/${button['element-6066-11e4-a52e-4f735466cecf']}/click`,'POST',{});
 await until('return browserRecoveryTest.reports.some(r=>r.error==="network")');
 await until('return !browserRecoveryTest.audio.paused&&browserRecoveryTest.audio.currentTime>7.1');
 const result=await js('return {tickets:browserRecoveryTest.tickets,position:browserRecoveryTest.position(),paused:browserRecoveryTest.audio.paused,lastReport:browserRecoveryTest.reports.at(-1),queue:browserRecoveryTest.state.queue.length};');
 assert.deepEqual(result.tickets,[7,7]);assert.equal(ticketRequests,2);assert.equal(result.queue,1);assert.equal(result.lastReport.state,'playing');assert.ok(result.position>7);
 const pauseButton=await call(`/session/${session}/element`,'POST',{using:'css selector',value:'#pause'});
 await call(`/session/${session}/element/${pauseButton['element-6066-11e4-a52e-4f735466cecf']}/click`,'POST',{});
 assert.equal(await js('return browserRecoveryTest.audio.paused'),true);
 console.log(JSON.stringify({passed:true,actualFirefoxAudioDecoded:true,realHttp503Recovered:true,desiredPositionPreserved:true,pauseApplied:true,ticketRequests,physicalAudioVerified:false}));
}finally{
 if(session)await call(`/session/${session}`,'DELETE').catch(()=>{});
 driver.kill();await server?.close();await rm(folder,{recursive:true,force:true});
}
