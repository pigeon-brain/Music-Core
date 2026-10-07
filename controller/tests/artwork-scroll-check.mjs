import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {createServer as netServer} from 'node:net';
import {createServer} from 'vite';
const pause=ms=>new Promise(r=>setTimeout(r,ms));
const folder=await mkdtemp(tmpdir()+'/musiccore-cover-scroll-');
const reserve=netServer();await new Promise(r=>reserve.listen(0,'127.0.0.1',r));const port=reserve.address().port;await new Promise(r=>reserve.close(r));
const driver=spawn(process.env.GECKODRIVER||'/snap/firefox/current/usr/lib/firefox/geckodriver',['--host','127.0.0.1','--port',String(port),'--log','fatal','--profile-root',folder],{stdio:'ignore'});
const base=`http://127.0.0.1:${port}`;let session,server;
async function call(path,method='GET',data){const response=await fetch(base+path,{method,headers:{'Content-Type':'application/json'},...(data?{body:JSON.stringify(data)}:{})});const result=await response.json();if(!response.ok)throw Error(JSON.stringify(result));return result.value;}
async function js(script){return call(`/session/${session}/execute/sync`,'POST',{script,args:[]});}
async function until(script){for(let n=0;n<100;n++){if(await js(script))return;await pause(50);}throw Error('Timed out: '+script);}
try{
 for(let n=0;n<100;n++){try{await call('/status');break;}catch{if(driver.exitCode!==null)throw Error('Browser driver exited');await pause(50);}}
 session=(await call('/session','POST',{capabilities:{alwaysMatch:{browserName:'firefox','moz:firefoxOptions':{binary:'/snap/firefox/current/usr/lib/firefox/firefox',args:['-no-remote','-headless']}}}})).sessionId;
 await call(`/session/${session}/window/rect`,'POST',{width:1000,height:800});
 server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/artwork-scroll-preview.html`});
 const ready=`return [...document.querySelectorAll('[data-album]')].filter(n=>{const b=n.getBoundingClientRect();return b.bottom>0&&b.top<innerHeight;}).every(n=>n.querySelector('img')?.naturalWidth===384);`;
 await until('return !!window.coverScrollTest');await until(ready);await pause(400);
 const samples=[];
 for(let n=1;n<=6;n++){
  await js(`scrollTo(0,${n*460});`);await pause(35);
  samples.push(await js(ready));
  assert.equal(await js("return document.querySelectorAll('[data-album] .artwork svg').length"),0,'loading covers do not pretend artwork is absent');
  await pause(220);
 }
 assert.ok(samples.every(Boolean),'covers one viewport ahead are ready during rapid scrolling');
 const recent='return coverScrollTest.requests.filter(r=>{const id=Number(r.url.split("/")[3]);return id>=40&&id<48;}).length';
 const beforeRecent=await js(recent);await js('scrollTo(0,2300);');await until(ready);
 assert.equal(await js(recent),beforeRecent,'returning to recent covers reuses URLs');
 await js('scrollTo(0,0);');await until(ready);
 const before=await js('return coverScrollTest.requests.filter(r=>Number(r.url.split("/")[3])<8).length');
 await js('coverScrollTest.setShown(false)');await until("return !document.getElementById('grid')");
 const idle=await js('return coverScrollTest.stats()');assert.equal(idle.users,0);assert.ok(idle.rgbaEstimateBytes<=24*1024*1024);
 await js('coverScrollTest.setShown(true)');await until(ready);
 assert.equal(await js('return coverScrollTest.requests.filter(r=>Number(r.url.split("/")[3])<8).length'),before,'remount retains recent covers');
 await js('coverScrollTest.setUser("second")');await until('return coverScrollTest.requests.some(r=>r.user==="second")');await until(ready);
 await js('scrollTo(0,document.body.scrollHeight)');await until("return [...document.querySelectorAll('.artwork')].at(-2)?.querySelector('svg')!==null && [...document.querySelectorAll('.artwork')].at(-2)?.getAttribute('aria-busy')==='false'");
 console.log(JSON.stringify({passed:true,rapidScrollReady:samples,recentCoversRefetched:0,identityIsolation:true,noCoverFallback:true,idleCache:idle}));
}finally{
 if(session)await call(`/session/${session}`,'DELETE').catch(()=>{});
 driver.kill();await server?.close();await rm(folder,{recursive:true,force:true});
}
