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
const base=`http://127.0.0.1:${port}`;let session,server,bidi;let messageId=0;
async function setViewport(width,height){const id=++messageId;const context=await call(`/session/${session}/window`);await new Promise((resolve,reject)=>{const receive=e=>{const value=JSON.parse(e.data);if(value.id===id){bidi.removeEventListener('message',receive);value.type==='error'?reject(Error(value.message)):resolve();}};bidi.addEventListener('message',receive);bidi.send(JSON.stringify({id,method:'browsingContext.setViewport',params:{context,viewport:{width,height}}}));});}
async function call(path,method='GET',data){const response=await fetch(base+path,{method,headers:{'Content-Type':'application/json'},...(data?{body:JSON.stringify(data)}:{})});const result=await response.json();if(!response.ok)throw Error(JSON.stringify(result));return result.value;}
async function js(script){return call(`/session/${session}/execute/sync`,'POST',{script,args:[]});}
async function until(script){for(let n=0;n<100;n++){if(await js(script))return;await pause(50);}throw Error('Timed out: '+script);}
try{
 for(let n=0;n<100;n++){try{await call('/status');break;}catch{if(driver.exitCode!==null)throw Error('Browser driver exited');await pause(50);}}
 const initialized=await call('/session','POST',{capabilities:{alwaysMatch:{browserName:'firefox',webSocketUrl:true,'moz:firefoxOptions':{binary:'/snap/firefox/current/usr/lib/firefox/firefox',args:['-no-remote','-headless']}}}});session=initialized.sessionId;bidi=new WebSocket(initialized.capabilities.webSocketUrl);await new Promise((resolve,reject)=>{bidi.addEventListener('open',resolve,{once:true});bidi.addEventListener('error',reject,{once:true});});
 await call(`/session/${session}/window/rect`,'POST',{width:1000,height:800});
 server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?long-metadata`});
 const visibleButton="return !!document.querySelector('.core-player .track-preferences button:not(:disabled)')";
 await until(visibleButton);
 const widths=[320,390,760,1440];const checked=[];
 for(const width of widths){
  await setViewport(width,844);await pause(150);
  await js("document.querySelector('.sidebar button[title=\"앨범\"]').click()");
  await until("return document.querySelectorAll('.album-grid .album-card').length>5");await pause(100);
  const geometry=await js("const cards=[...document.querySelectorAll('.album-grid .album-card')].slice(0,3).map(n=>n.getBoundingClientRect().toJSON());const text=document.querySelector('.album-card-title strong');const heart=document.querySelector('.core-player .track-preferences button').getBoundingClientRect();return {width:innerWidth,overflow:document.documentElement.scrollWidth-innerWidth,cards,font:parseFloat(getComputedStyle(text).fontSize),heartWidth:heart.width,heartHeight:heart.height};");
  assert.ok(geometry.overflow<=1,JSON.stringify(geometry));
  assert.equal(geometry.width,width,'actual viewport matches requested mobile width');
  if(geometry.width<=760){assert.equal(geometry.cards[0].top,geometry.cards[1].top);assert.ok(geometry.cards[2].top>geometry.cards[1].top);assert.ok(geometry.font>=14);}
  assert.ok(geometry.heartWidth>=36&&geometry.heartHeight>=36,'favorite touch target');checked.push(geometry.width);
 }
 await js("document.querySelector('.core-player .track-preferences button').click()");
 await until("return document.querySelector('.core-player .track-preferences button').getAttribute('aria-pressed')==='true'");
 assert.equal(await js("return window.lastPreferencePatch.favorite"),true);assert.equal(await js("return window.lastPreferencePatch.expected_version"),1);
 assert.equal(await js("return document.querySelectorAll('.playlist-nav').length"),0,'no expanded playlist list');
 await js("document.querySelector('.sidebar button[title=\"나의 재생목록\"]').click()");
 await until("return !!document.querySelector('main .playlist-list') || document.querySelector('main h1')?.textContent==='재생목록'");
 assert.equal(await js("return document.querySelector('.sidebar .nav-count').textContent"),'130');
 console.log(JSON.stringify({passed:true,viewportWidths:checked,mobileAlbumColumns:2,titleMinimumPixels:14,playbarFavoriteSaved:true,playlistNavigation:true}));
}finally{
 bidi?.close();
 if(session)await call(`/session/${session}`,'DELETE').catch(()=>{});
 driver.kill();await server?.close();await rm(folder,{recursive:true,force:true});
}
