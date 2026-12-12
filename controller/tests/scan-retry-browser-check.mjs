import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});const page=await browser.newPage({viewport:{width:360,height:760}});
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/scan-retry-preview.html`);const button=page.getByRole('button',{name:'같은 범위로 재시도'});await button.waitFor();assert.match(await page.locator('body').textContent(),/선택 폴더 스캔.*Compilation\/CD2/);
 await button.click();await page.waitForFunction(()=>retryFixture.submitted.length===1);assert.deepEqual(await page.evaluate(()=>retryFixture.calls[0]),{path:'/scans/failed-job/retry',method:'POST',body:{}});
 await page.evaluate(()=>retryFixture.mode='conflict');await button.click();await page.getByRole('alert').waitFor();assert.equal(await button.count(),0);assert.doesNotMatch(await page.locator('body').textContent(),/upstream-sensitive-detail/);
 await page.getByRole('button',{name:'작업 상태 다시 확인'}).click();await page.getByRole('button',{name:'기존 재시도 상태 확인'}).click();await page.waitForFunction(()=>retryFixture.submitted.length===2);assert.equal(await page.evaluate(()=>retryFixture.calls.at(-1).method),'GET');
 for(const mode of ['root','legacy']){await page.evaluate(mode=>retryRender(mode),mode);await page.getByText(mode==='root'?/교체 폴더를 다시 검증해야/:/이전 작업의 범위 기록이 없어/).waitFor();assert.equal(await button.count(),0);}
 await page.evaluate(()=>retryRender('normal'));await button.waitFor();assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);await page.screenshot({path:'/tmp/musiccore-scan-retry-360.png',fullPage:true});
 await page.evaluate(()=>retryFixture.mode='late');await button.click();await page.waitForFunction(()=>typeof releaseRetry==='function');await page.evaluate(()=>retryRender('new'));await page.locator('[data-job="new-job"]').waitFor();await page.evaluate(()=>releaseRetry());await page.waitForTimeout(50);assert.equal(await page.evaluate(()=>retryFixture.submitted.length),2);
 console.log('PASS: original folder visible, scope-free POST, conflict recheck, existing child GET, root/legacy block, stale response ignored, mobile layout');
}finally{await browser?.close();await server.close();}
