import assert from 'node:assert/strict';
import {createServer} from 'vite';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [1100,360]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/scan-failure-preview.html`);await page.locator('.library-card>summary').click();
  await page.getByRole('alert').waitFor();assert.equal(await page.locator('.library-card .badge.good').count(),0,'failed scan cannot use success badge');assert.match(await page.getByRole('alert').textContent(),/인증이 거부/);assert.doesNotMatch(await page.locator('body').textContent(),/sensitive-upstream-detail/);
  assert.match(await page.locator('body').textContent(),/마지막 전체 스캔 성공/);assert.match(await page.getByRole('status').textContent(),/확인한 파일 12개.*읽은 파일 4개.*오류 1개/);
  for(const code of ['source_changed','timeout','__proto__']){await page.evaluate(code=>scanFailureFixture(code),code);await page.waitForTimeout(30);assert.equal(await page.getByRole('alert').count(),1);}
  assert.match(await page.getByRole('alert').textContent(),/원인이 확인되지 않은 오류/);assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.evaluate(()=>scanFailureFixture('authentication'));await page.screenshot({path:`/tmp/musiccore-scan-failure-${width}.png`,fullPage:true});assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: typed failure guidance, raw error suppression, progress and last-success distinction, unknown-code fallback, mobile layout');
}finally{await browser?.close();await server.close();}
