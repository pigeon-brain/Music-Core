import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();
let browser;
try{
 browser=await chromium.launch({headless:true});
 for(const width of [1180,390]){
  const page=await browser.newPage({viewport:{width,height:844}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/original-cover-preview.html?gallery`);
  await page.waitForFunction(()=>document.querySelector('img[alt="목록 썸네일"]')?.naturalWidth===384);
  const requests=()=>page.evaluate(()=>window.originalCoverTest.requests.map(r=>r.url));
  assert.ok((await requests()).every(url=>url.endsWith('?size=384')),'list must not fetch original');
  await page.getByRole('button',{name:'검증 앨범 커버 확대',exact:true}).click();
  await page.waitForFunction(()=>{const image=document.querySelector('.cover-lightbox img');return image?.naturalWidth===3000&&image?.naturalHeight===3000;});
  assert.equal((await requests()).filter(url=>url.endsWith('?size=0')).length,1);
  const image=await page.locator('.cover-lightbox img').boundingBox();assert.ok(image.width<=width&&image.height<=844);
  await page.screenshot({path:`/tmp/musiccore-original-cover-${width}.png`});
  await page.getByRole('button',{name:'커버 확대 닫기',exact:true}).click();
  assert.equal(await page.locator('img[alt="목록 썸네일"]').evaluate(e=>e.naturalWidth),384);
  assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: list requests 384px only; click requests original 3000x3000; desktop/mobile viewer fits.');
}finally{await browser?.close();await server.close();}
