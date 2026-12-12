import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:900}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/pending-save-preview.html`);
  const panel=page.getByRole('region',{name:'미완료 보관 다운로드'});await panel.waitFor();assert.match(await panel.innerText(),/2 \/ 5곡 확인됨/);
  await page.screenshot({path:`/tmp/musiccore-pending-save-${width}.png`,fullPage:true});
  await panel.getByRole('button',{name:'남은 곡 다시 받기'}).click();await panel.getByRole('button',{name:'일시 중단'}).click();await panel.getByRole('button',{name:'남은 곡 다시 받기'}).waitFor();assert.equal(await page.getByRole('button',{name:'기존 보관 음악 저장곡 재생'}).count(),1);
  await panel.getByRole('button',{name:'남은 곡 다시 받기'}).click();assert.equal(await panel.getByRole('button',{name:'미완료 작업 취소'}).isDisabled(),true);await panel.waitFor({state:'hidden'});
  assert.equal(await page.getByRole('button',{name:'퇴근길에 듣는 음악 저장곡 재생'}).count(),1);assert.deepEqual(await page.evaluate(()=>pendingCalls),[{action:'retry-save',id:'pending-one'},{action:'retry-save',id:'pending-one'}]);
  await page.reload();await panel.waitFor();await panel.getByRole('button',{name:'미완료 작업 취소'}).click();await panel.waitFor({state:'hidden'});assert.equal(await page.getByRole('button',{name:'기존 보관 음악 저장곡 재생'}).count(),1);assert.deepEqual(await page.evaluate(()=>pendingCalls),[{action:'discard-save',id:'pending-one'}]);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);assert.deepEqual(errors,[]);
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/pending-save-preview.html?auth`);
  await panel.waitFor();assert.match(await panel.innerText(),/로그인 확인 필요/);
  assert.match(await panel.innerText(),/로그인 정보와 보관 권한/);
  assert.deepEqual(await page.evaluate(()=>pendingCalls),[],'auth state never retries automatically');
  await page.screenshot({path:`/tmp/musiccore-pending-auth-${width}.png`,fullPage:true});
  await panel.getByRole('button',{name:'로그인 확인 후 다시 받기'}).click();
  await panel.getByRole('button',{name:'일시 중단'}).waitFor();await panel.waitFor({state:'hidden'});
  assert.deepEqual(await page.evaluate(()=>pendingCalls),[{action:'retry-save',id:'pending-one'}]);
  assert.equal(await page.getByRole('button',{name:'기존 보관 음악 저장곡 재생'}).count(),1);
  await page.close();
 }
 console.log('PASS: pending progress, scoped retry, pause, complete publication and discard retaining existing plan at360/1100');
}finally{await browser?.close();await server.close();}
