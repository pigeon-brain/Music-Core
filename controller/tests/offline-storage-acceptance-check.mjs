import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {mkdtemp,rm} from 'node:fs/promises';
import {createServer as createHTTPServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const profile=await mkdtemp(join(tmpdir(),'musiccore-offline-acceptance-'));
const digest=buffer=>createHash('sha256').update(buffer).digest('hex');

function wave(seconds,frequency){
  const rate=16000,samples=seconds*rate,bytes=Buffer.alloc(44+samples*2);
  bytes.write('RIFF',0);bytes.writeUInt32LE(bytes.length-8,4);
  bytes.write('WAVEfmt ',8);bytes.writeUInt32LE(16,16);
  bytes.writeUInt16LE(1,20);bytes.writeUInt16LE(1,22);
  bytes.writeUInt32LE(rate,24);bytes.writeUInt32LE(rate*2,28);
  bytes.writeUInt16LE(2,32);bytes.writeUInt16LE(16,34);
  bytes.write('data',36);bytes.writeUInt32LE(samples*2,40);
  for(let n=0;n<samples;n++)bytes.writeInt16LE(Math.round(3000*Math.sin(n*2*Math.PI*frequency/rate)),44+n*2);
  return bytes;
}
const originals={
  shared:wave(8,220),exclusive:wave(10,330),staged:wave(12,440),waiting:wave(14,550),
};
const track=id=>({id,title:id,duration:(originals[id].length-44)/32000,size:originals[id].length,suffix:'wav'});
const downloads=[],sourceErrors=[],attemptedOffline=[];
let playlist=['shared','shared'];
let interrupt=false;
let authenticationRequired=false;
let originOffline=false;
const source=createHTTPServer(async(req,res)=>{
  try{
    const url=new URL(req.url,'http://127.0.0.1');
    if(url.pathname==='/subsonic-stream'){
      res.setHeader('Access-Control-Allow-Origin','*');
      const id=url.searchParams.get('id');
      assert.equal(url.searchParams.get('download'),'1','unexpected remote streaming instead of local playback');
      assert.equal(url.searchParams.get('format'),'raw');
      assert.ok(originals[id],'request for an unknown original');
      downloads.push(id);
      if(id==='waiting'&&authenticationRequired){
        res.writeHead(401,{'Content-Type':'application/json'});
        res.end('{}');
        return;
      }
      if(id==='waiting'&&interrupt){
        res.writeHead(200,{'Content-Type':'audio/wav','Content-Length':originals[id].length});
        res.write(originals[id].subarray(0,128));
        setTimeout(()=>res.destroy(),20);
        return;
      }
      res.writeHead(200,{'Content-Type':'audio/wav','Content-Length':originals[id].length});
      res.end(originals[id]);
      return;
    }
    const chunks=[];
    for await(const chunk of req)chunks.push(chunk);
    const content=Buffer.concat(chunks).toString();
    const params=content?JSON.parse(content):{};
    let data;
    switch(url.pathname){
    case '/__offline_source/getSong':
      data={song:track(params.id)};
      break;
    case '/__offline_source/getPlaylist':
      assert.equal(params.id,'kept-source');
      data={playlist:{id:params.id,name:'Kept source',songCount:playlist.length,entry:playlist.map(track)}};
      break;
    case '/__offline_source/scrobble':
      data={};
      break;
    default:
      throw Error('Unexpected loopback music source path '+url.pathname);
    }
    res.writeHead(200,{'Content-Type':'application/json'});
    res.end(JSON.stringify({data,total:null}));
  }catch(error){
    sourceErrors.push(error.message);
    res.writeHead(500);
    res.end();
  }
});

let server,context,target;
let stage="starting loopback servers";
const watchdog=setTimeout(()=>{
  console.error('Timed out',stage,downloads,sourceErrors,browserErrors);
  void context?.close();
},50000).unref();
const browserErrors=[];
const total=ids=>ids.reduce((bytes,id)=>bytes+originals[id].length,0);
const hashes=ids=>ids.map(id=>digest(originals[id])).sort();
const read=(page,body)=>page.evaluate(body=>offlineStorageAcceptance.offline(body),body);
const physical=page=>page.evaluate(()=>offlineStorageAcceptance.savedMedia());
const usedEquals=async(page,...ids)=>{
  const files=await physical(page);
  assert.deepEqual(files.map(file=>file.sha256).sort(),hashes(ids));
  assert.equal(files.reduce((sum,file)=>sum+file.bytes,0),total(ids));
  assert.equal((await read(page)).used_bytes,total(ids));
};
const offlinePreview=async(width)=>{
  context=await chromium.launchPersistentContext(profile,{headless:true,viewport:{width,height:900}});
  const page=context.pages()[0]??await context.newPage();
  page.setDefaultTimeout(8500);
  page.on('pageerror',error=>browserErrors.push(error.message));
  page.on('request',request=>{
    const url=new URL(request.url());
    if(originOffline&&(url.origin===target||url.pathname.startsWith('/__offline_source/')))attemptedOffline.push(url.pathname);
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/offline-storage-acceptance.html?source=${encodeURIComponent(target)}`);
  await page.getByRole('heading',{name:'저장된 음악'}).waitFor();
  await page.getByRole('button',{name:'보관하지 않는 파일 정리'}).waitFor();
  return page;
};

try{
  await new Promise((resolve,reject)=>source.listen(0,'127.0.0.1',resolve).once('error',reject));
  target=`http://127.0.0.1:${source.address().port}`;
  server=await createServer({
    root:fileURLToPath(new URL('..',import.meta.url)),configFile:false,logLevel:'error',plugins:[react()],
    server:{host:'127.0.0.1',port:0,proxy:{'/__offline_source':target}},
  });
  await server.listen();

  stage="opening the original profile";
  const page=await offlinePreview(1100);
  const save=(name,selection)=>read(page,{action:'save',name,source:selection});
  stage="saving two plans";
  await save('해제할 목록',{asset_ids:['shared','exclusive']});
  await save('유지할 목록',{playlist_id:'kept-source'});
  await usedEquals(page,'shared','exclusive');
  assert.deepEqual(downloads,['shared','exclusive'],'duplicate/shared occurrence downloaded more than once');

  stage="removing one plan";
  const before=await read(page);
  const removedPlan=before.plans.find(plan=>plan.name==='해제할 목록');
  const keptPlan=before.plans.find(plan=>plan.name==='유지할 목록');
  const planBytes=before.plan_storage.find(entry=>entry.id===removedPlan.id);
  assert.deepEqual(planBytes,{id:removedPlan.id,stored_bytes:total(['shared','exclusive']),
    shared_bytes:originals.shared.length,reclaimable_bytes:originals.exclusive.length});
  await page.getByRole('button',{name:'해제할 목록 보관 해제'}).click();
  const dialog=page.getByRole('dialog',{name:'보관 목록 해제'});
  await dialog.waitFor();
  const expected=await page.evaluate(({shared,exclusive})=>({
    shared:offlineStorageAcceptance.formatStorageSize(shared),
    exclusive:offlineStorageAcceptance.formatStorageSize(exclusive),
  }),{shared:originals.shared.length,exclusive:originals.exclusive.length});
  assert.equal(await dialog.locator('dl div').filter({hasText:'다른 목록에서 계속 보관'}).locator('dd').innerText(),expected.shared);
  assert.equal(await dialog.locator('dl div').filter({hasText:'확보 예상 용량'}).locator('dd').innerText(),expected.exclusive);
  await dialog.getByRole('button',{name:'보관 해제',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  const after=await read(page);
  assert.equal(before.used_bytes-after.used_bytes,planBytes.reclaimable_bytes);
  assert.deepEqual(after.plans,[keptPlan]);
  await usedEquals(page,'shared');

  stage="interrupting a refresh";
  playlist=['shared','staged','waiting','shared'];
  interrupt=true;
  await page.getByRole('button',{name:'유지할 목록 보관 목록 새로 고침'}).click();
  const panel=page.getByRole('region',{name:'미완료 보관 다운로드'});
  await panel.getByText('2 / 4곡 확인됨',{exact:true}).waitFor();
  await page.getByRole('alert').waitFor();
  assert.deepEqual((await read(page)).plans,[keptPlan],'interrupted replacement published a partial plan');
  await usedEquals(page,'shared','staged');
  assert.deepEqual(downloads.slice(-2),['staged','waiting']);

  stage="retrying with insufficient storage";
  interrupt=false;
  await read(page,{action:'limit',bytes:total(['shared','staged'])});
  const downloadsBeforeQuota=downloads.length;
  await panel.getByRole('button',{name:'남은 곡 다시 받기'}).click();
  await panel.getByText(/저장 한도/).waitFor();
  assert.deepEqual(downloads.slice(downloadsBeforeQuota),['waiting'],'verified prefix was downloaded again');
  assert.deepEqual((await read(page)).plans,[keptPlan],'quota refusal discarded the old published plan');
  await usedEquals(page,'shared','staged');
  assert.equal((await read(page)).pending_save.status,'partial');

  stage="persisting the authentication requirement";
  authenticationRequired=true;
  await panel.getByRole('button',{name:'남은 곡 다시 받기'}).click();
  await panel.getByText('로그인 확인 필요',{exact:true}).waitFor();
  const authentication=(await read(page)).pending_save;
  assert.equal(authentication.status,'auth_required');
  assert.equal(authentication.done,2);
  assert.deepEqual((await read(page)).plans,[keptPlan]);
  await context.close();
  context=undefined;

  stage="stopping the music source";
  originOffline=true;
  await new Promise((resolve,reject)=>source.close(error=>error?reject(error):resolve()));
  stage="opening the cold profile";
  const cold=await offlinePreview(360);
  const restored=cold.getByRole('region',{name:'미완료 보관 다운로드'});
  await restored.getByText('2 / 4곡 확인됨',{exact:true}).waitFor();
  await restored.getByText('로그인 확인 필요',{exact:true}).waitFor();
  assert.deepEqual((await read(cold)).pending_save,authentication);
  assert.deepEqual((await read(cold)).plans,[keptPlan],'cold profile lost the saved plan');
  await usedEquals(cold,'shared','staged');
  assert.equal(await cold.locator('audio').evaluate(audio=>audio.paused),true);
  stage='playing the stored WAV';
  await cold.getByRole('button',{name:'유지할 목록 저장곡 재생'}).click();
  await cold.waitForFunction(()=>{
    const audio=document.querySelector('audio');
    return !audio.paused&&audio.currentTime>.3&&audio.readyState>=2&&audio.currentSrc.startsWith('blob:');
  });
  assert.equal(await cold.locator('audio').evaluate(audio=>audio.duration),8,'playback did not decode the shared original');
  const beforeAdvance=await cold.locator('audio').evaluate(audio=>audio.currentTime);
  await cold.waitForFunction(previous=>document.querySelector('audio').currentTime>previous+.25,beforeAdvance);
  const queue=await cold.evaluate(()=>offlineStorageAcceptance.current());
  assert.deepEqual(queue.queue.map(entry=>entry.asset_id),['shared','shared']);
  assert.notEqual(queue.queue[0].id,queue.queue[1].id);
  assert.deepEqual(await cold.evaluate(()=>offlineStorageAcceptance.errors),[]);
  assert.deepEqual(attemptedOffline,[],'cold start or local playback tried the stopped music source');
  assert.deepEqual(sourceErrors,[]);
  assert.deepEqual(browserErrors,[]);
  console.log('PASS persisted Direct API/IndexedDB shared removal, staged disconnect and quota rejection, cold Chromium restart and decoded original WAV');
}catch(error){
  console.error(stage,sourceErrors,browserErrors);
  throw error;
}finally{
  clearTimeout(watchdog);
  await context?.close();
  await server?.close();
  if(source.listening)await new Promise(resolve=>source.close(resolve));
  await rm(profile,{recursive:true,force:true});
}
