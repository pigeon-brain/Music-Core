import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});const page=await browser.newPage({viewport:{width:1100,height:800}});await page.clock.install();
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/analysis-status-preview.html`);await page.locator('summary').waitFor();
 assert.equal(await page.evaluate(()=>analysisFixture.calls.length),0);
 await page.locator('summary').click();await page.getByRole('progressbar').waitFor();assert.equal(await page.getByRole('progressbar').getAttribute('value'),'42');
 assert.match(await page.locator('.analysis-scope').textContent(),/개별 곡/);assert.match(await page.locator('.analysis-scope').textContent(),/엔진 전체/);
 await page.clock.fastForward(15001);await page.waitForFunction(()=>analysisFixture.calls.length>=2);
 await page.locator('summary').click();const closedCalls=await page.evaluate(()=>analysisFixture.calls.length);await page.clock.fastForward(30000);assert.equal(await page.evaluate(()=>analysisFixture.calls.length),closedCalls);
 await page.evaluate(()=>analysisFixture.mode='complete');await page.locator('summary').click();await page.waitForFunction(()=>document.querySelector('[role=status]')?.textContent==='최근 분석 작업 완료');assert.equal(await page.getByRole('progressbar').count(),0);assert.match(await page.locator('body').textContent(),/이후 추가하거나 변경한 음악/);
 const reload=page.getByRole('button',{name:'분석 작업 상태 다시 확인'});
 await page.evaluate(()=>analysisFixture.mode='unknown');await reload.click();await page.getByText('현재 제공되는 작업 기록에서 분석 상태를 확인할 수 없습니다.').waitFor();
 await page.evaluate(()=>analysisFixture.mode='404');await reload.click();await page.getByRole('alert').waitFor();assert.doesNotMatch(await page.locator('body').textContent(),/sensitive-provider-detail/);
 await page.evaluate(()=>{analysisFixture.mode='running';analysisFixture.progress=150;});await reload.click();await page.waitForFunction(()=>document.querySelector('[role=status]')?.textContent==='분석 작업 진행 중');assert.equal(await page.getByRole('progressbar').count(),0);
 await page.evaluate(()=>analysisFixture.progress=42);await reload.click();await page.getByRole('progressbar').waitFor();
 for(const width of [1100,360]){await page.setViewportSize({width,height:800});assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);await page.screenshot({path:`/tmp/musiccore-analysis-status-${width}.png`,fullPage:true});}
 await page.evaluate(()=>analysisFixture.mode='late');await reload.click();await page.waitForFunction(()=>typeof releaseAnalysisReply==='function');await page.evaluate(()=>switchAnalysisConnection());await page.waitForFunction(()=>document.querySelector('[role=status]')?.textContent==='최근 분석 작업 완료');await page.evaluate(()=>releaseAnalysisReply());await page.clock.fastForward(100);assert.equal(await page.getByRole('status').textContent(),'최근 분석 작업 완료');
 assert.ok(await page.evaluate(()=>analysisFixture.calls.every(method=>method==='GET')));
 console.log('PASS: lazy read-only query, engine scope, active polling, close cancellation, unknown/unsupported, invalid percent, stale connection response, mobile layout');
}finally{await browser?.close();await server.close();}
