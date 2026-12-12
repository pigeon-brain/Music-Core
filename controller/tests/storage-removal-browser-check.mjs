import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:850}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/storage-removal-preview.html`);
  const trigger=page.getByRole('button',{name:'저녁에 듣는 음악 보관 해제',exact:true});await trigger.click();
  const dialog=page.getByRole('dialog',{name:'보관 목록 해제'});await dialog.waitFor();
  assert.match(await dialog.innerText(),/5 MiB/);assert.match(await dialog.innerText(),/4 MiB/);assert.match(await dialog.innerText(),/3 MiB/);
  assert.equal(await page.evaluate(()=>storageCalls.length),0);
  await page.screenshot({path:`/tmp/musiccore-storage-remove-${width}.png`,fullPage:true});
  await dialog.getByRole('button',{name:'취소',exact:true}).click();await trigger.focus();await page.keyboard.press('Enter');await dialog.waitFor();
  await page.evaluate(()=>changeStoredPlan());await dialog.getByRole('button',{name:'보관 해제',exact:true}).click();await dialog.getByRole('alert').waitFor();assert.equal(await trigger.count(),1);
  await page.keyboard.press('Escape');await trigger.click();await dialog.waitFor();await dialog.getByRole('button',{name:'보관 해제',exact:true}).click();await dialog.waitFor({state:'hidden'});
  assert.equal(await trigger.count(),0);assert.equal(await page.evaluate(()=>storageCalls.at(-1).expected_updated),2);assert.deepEqual(errors,[]);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);await page.close();
 }
 console.log('PASS: fresh removal size, shared and retained reasons, cancellation, stale plan refusal, refetch and guarded removal at360/1100');
}finally{await browser?.close();await server.close();}
