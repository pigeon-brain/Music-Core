import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:900}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  const url=`http://127.0.0.1:${server.httpServer.address().port}/tests/offline-retry-preview.html`;
  await page.goto(url);const retry=page.getByRole('button',{name:'저녁 산책 남은 곡 다시 받기',exact:true});await retry.waitFor();assert.equal(await page.getByRole('button',{name:'설정 저장',exact:true}).isVisible(),false);await page.getByText('저장 및 다운로드 설정',{exact:true}).click();assert.equal(await page.getByRole('button',{name:'설정 저장',exact:true}).isVisible(),true);await page.getByText('저장 및 다운로드 설정',{exact:true}).click();assert.equal(await page.getByRole('button',{name:'출근길 남은 곡 다시 받기'}).count(),0);
  await page.screenshot({path:`/tmp/musiccore-offline-retry-${width}.png`,fullPage:true});await retry.click();await retry.waitFor({state:'hidden'});assert.deepEqual(await page.evaluate(()=>offlineRetryCalls),[{action:'retry-plan',plan_id:'failed'}]);
  await page.goto(url+'?paused');await retry.waitFor();assert.equal(await retry.isDisabled(),true);assert.equal(await page.evaluate(()=>offlineRetryCalls.length),0);
  const waiting=page.getByText('비종량제 네트워크 연결을 기다리는 중입니다.',{exact:true});
  await page.goto(url+'?metered');await waiting.waitFor();assert.equal(await retry.isDisabled(),false);
  await page.goto(url+'?metered&paused');await retry.waitFor();assert.equal(await waiting.count(),0);
  await page.goto(url+'?auth');await page.getByText('현재 계정의 인증을 확인한 뒤 이 목록만 다시 받습니다.',{exact:true}).waitFor();
  await page.goto(url+'?legacy');await page.getByRole('button',{name:'저녁 산책 저장곡 재생',exact:true}).waitFor();assert.equal(await retry.count(),0);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: native plan-scoped action, metered wait and paused guard, auth explanation and legacy bridge compatibility at360/1100');
}finally{await browser?.close();await server.close();}
