import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/virtual-queue-preview.html`);
  const rows=page.locator('.queue-entries>li'),scroll=page.locator('.queue-panel-scroll');await page.locator('[data-entry-id="entry-5000"]').waitFor();assert.ok(await rows.count()<30);
  const start=performance.now();await scroll.evaluate(el=>el.scrollTop=el.scrollHeight);await page.locator('[data-entry-id="entry-9999"]').waitFor({timeout:5000}).catch(async e=>{console.log(await scroll.evaluate(el=>({top:el.scrollTop,height:el.scrollHeight,client:el.clientHeight,ids:[...el.querySelectorAll('[data-entry-id]')].map(x=>x.dataset.entryId)})));throw e;});assert.ok(await rows.count()<30);
  console.log(JSON.stringify({width,jumpToEndMs:Math.round(performance.now()-start),mounted:await rows.count()}));
  await page.getByRole('button',{name:'현재 곡 위치',exact:true}).click();const current=page.locator('[data-entry-id="entry-5000"]');await current.waitFor();
  await current.getByRole('button',{name:'5001번 큐 항목 재생'}).focus();await page.keyboard.press('End');await page.waitForFunction(()=>document.activeElement.closest('[data-entry-id]')?.dataset.entryId==='entry-9999');assert.ok(await rows.count()<30);
  await page.keyboard.press('Home');await page.waitForFunction(()=>document.activeElement.closest('[data-entry-id]')?.dataset.entryId==='entry-0');await page.keyboard.press('ArrowDown');await page.waitForFunction(()=>document.activeElement.closest('[data-entry-id]')?.dataset.entryId==='entry-1');await page.keyboard.press('ArrowUp');await page.waitForFunction(()=>document.activeElement.closest('[data-entry-id]')?.dataset.entryId==='entry-0');
  await page.getByRole('button',{name:'1번 큐 항목 제거',exact:true}).click();await page.waitForFunction(()=>queueEvents.at(-1)?.payload?.entry_id==='entry-0');
  assert.equal(await page.locator('[data-entry-id="entry-1"]').count(),1);await page.getByRole('button',{name:'재생목록 한 단계 되돌리기'}).click();await page.locator('[data-entry-id="entry-0"]').waitFor();
  const grip=page.locator('[data-entry-id="entry-0"] .queue-grip');await grip.focus();await page.keyboard.press('Space');await page.locator('[data-dragging="true"]').waitFor();await page.keyboard.press('ArrowDown');await page.waitForTimeout(100);await page.keyboard.press('Space');await page.waitForFunction(()=>queueEvents.at(-1)?.action==='move');
  assert.deepEqual(await page.evaluate(()=>queueEvents.at(-1).move),{entry_id:'entry-0',before_entry_id:'entry-2'});
  await page.getByRole('button',{name:'재생목록 한 단계 되돌리기'}).click();await page.getByRole('button',{name:'현재 곡 위치',exact:true}).click();await page.locator('[data-entry-id="entry-5000"]').waitFor();await page.screenshot({path:`/tmp/musiccore-virtual-queue-${width}.png`,fullPage:true});
  await page.getByRole('button',{name:'재생목록 검색',exact:true}).click();await page.getByRole('searchbox',{name:'재생목록 검색어'}).fill('테스트 곡 9999');await page.waitForFunction(()=>document.querySelectorAll('.queue-entries>li').length===1);assert.equal(await page.locator('[data-entry-id="entry-9999"]').count(),1);
  assert.deepEqual(errors,[]);assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);await page.close();
 }
 console.log('PASS: 10k virtual queue, current jump, continuous end, keyboard Home/End, duplicate occurrence removal and undo, filtered identity');
}finally{await browser?.close();await server.close();}
