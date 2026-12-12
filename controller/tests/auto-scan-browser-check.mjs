import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/auto-scan-preview.html`);
  await page.locator('.library-card>summary').click();const panel=page.locator('.auto-scan-status');
  await panel.getByText('자동 스캔 일시 정지',{exact:true}).waitFor();
  assert.match(await panel.textContent(),/연속 실패 3회.*수동 스캔은 계속 사용할 수/s);
  assert.equal(await page.getByRole('button',{name:'다시 스캔',exact:true}).isEnabled(),true);
  assert.doesNotMatch(await panel.textContent(),/다음 확인 예정/);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.screenshot({path:`/tmp/musiccore-auto-scan-${width}.png`,fullPage:true});
  await page.evaluate(()=>autoScanFixture('waiting','startup_cooldown'));await panel.getByText(/다음 확인 예정/).waitFor();
  assert.match(await panel.textContent(),/바로 반복하지 않고/);
  await page.evaluate(()=>autoScanFixture('__proto__','private-error'));await panel.getByText('자동 스캔 상태를 확인할 수 없습니다').waitFor();
  assert.doesNotMatch(await panel.textContent(),/private-error|다음 확인 예정/);assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: auto scan pause, manual recovery available, waiting timestamp, unknown fallback, mobile and desktop layout');
}finally{await browser?.close();await server.close();}
