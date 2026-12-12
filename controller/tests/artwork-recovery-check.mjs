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
 await call(`/session/${session}/url`,'POST',{url:`http://127.0.0.1:${server.httpServer.address().port}/tests/artwork-recovery-preview.html`});
 await until('return !!window.artworkRecoveryTest');
 await until('return artworkRecoveryTest.calls.cancelled===1');
 await js('artworkRecoveryTest.setShown(false)');
 await until(`return ['temporary','network','decode'].every(id=>document.querySelector('[data-cover="'+id+'"] img')?.naturalWidth===384);`);
 await pause(6000);
 assert.deepEqual(await js('return artworkRecoveryTest.calls'),{temporary:3,network:2,decode:2,missing:1,denied:1,permanent:4,cancelled:1});
 await js('artworkRecoveryTest.recover()');
 await until(`return document.querySelector('[data-cover="permanent"] img')?.naturalWidth===384;`);
 await js(`const frame=document.createElement('iframe');frame.id='mobile';frame.style='border:0;width:320px;height:900px';frame.src=location.href;document.body.replaceChildren(frame);`);
 const widths=[];
 const gainLayout=`return ['음량 보정','음량 보정 추가 조정'].map(label=>{
  const select=document.querySelector('select[aria-label="'+label+'"]'),row=select.closest('.setting-row');
  const field=select.getBoundingClientRect(),copy=row.querySelector('div').getBoundingClientRect();
  return copy.width>=80&&field.left>copy.left&&field.right<=row.getBoundingClientRect().right+1;
 });`;
 for(const width of [320,360,390,412]){
  await call(`/session/${session}/frame`,'POST',{id:null});
  await js(`document.querySelector('iframe').style.width='${width}px';`);
  await call(`/session/${session}/frame`,'POST',{id:0});
  await js('scrollTo(0,0)');
  await until('return !!document.querySelector(".import-completed")');
  const result=await js(`const root=document.querySelector('.state-import'),button=root.querySelector('.import-services button'),receipt=button.querySelector('.import-completed');return {width:innerWidth,root:root.getBoundingClientRect().width,button:button.getBoundingClientRect().width,receipt:receipt.getBoundingClientRect().width,overflow:root.scrollWidth>root.clientWidth||button.scrollWidth>button.clientWidth,closed:!root.querySelector('details').open};`);
  assert.equal(result.width,width);assert.equal(result.overflow,false,JSON.stringify(result));assert.equal(result.closed,true);widths.push(result);
  assert.deepEqual(await js(gainLayout),[true,true],`ReplayGain controls at ${width}px`);
  const logos=await js(`return [...document.querySelectorAll('.source-choice-grid')].slice(0,2).map(grid=>[...grid.querySelectorAll('button')].map(b=>({offset:b.firstElementChild.getBoundingClientRect().left-b.getBoundingClientRect().left,name:b.textContent,overflow:b.scrollWidth>b.clientWidth})));`);
  for(const group of logos){assert.ok(group.every(x=>!x.overflow));assert.ok(group.every(x=>Math.abs(x.offset-group[0].offset)<1));}
 }
 await js(`document.querySelector('.state-import details').open=true;document.querySelector('.import-services button:last-child').click();`);
 assert.equal(await js(`return document.querySelector('.state-import details').open`),true,'user disclosure choice survives source changes');
 await js(`const select=document.querySelector('[aria-label="다시 시작 기준 시간"]');select.value='5';select.dispatchEvent(new Event('change',{bubbles:true}));`);
 assert.equal(await js(`return JSON.parse(localStorage.getItem('music-core.playback-preferences')).restartPreviousSeconds`),5);
 await js(`document.querySelector('[aria-label="이전 버튼으로 현재 곡 다시 시작"]').click()`);
 assert.equal(await js(`return document.querySelector('[aria-label="다시 시작 기준 시간"]').disabled`),true);
 assert.equal(await js(`return document.querySelector('.quality-settings').textContent.includes('저장된 설정')||document.querySelector('.quality-settings').textContent.includes('변환 방식과 적용 시점')||document.querySelector('.quality-settings').textContent.includes('자동 판정이 불가능')`),false);
 await js(`const select=document.querySelector('select[aria-label="음량 보정"]');select.value='track';select.dispatchEvent(new Event('change',{bubbles:true}));`);
 assert.equal(await js(`return JSON.parse(localStorage.getItem('music-core.replay-gain')).mode`),'track');
 console.log(JSON.stringify({passed:true,coverRecoveryWithoutNavigation:true,boundedRetry:true,noRetryForMissingOrDenied:true,cancelledRetryOnUnmount:true,recoveryOnReconnect:true,mobileImport:widths,sourceIconsAligned:true,userDisclosurePreserved:true,restartSecondsSaved:true,streamTextRemoved:true,replayGainLayout:true,trackGainSaved:true}));
}finally{
 if(session)await call(`/session/${session}`,'DELETE').catch(()=>{});
 driver.kill();await server?.close();await rm(folder,{recursive:true,force:true});
}
