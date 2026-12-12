import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [1180,390]){
  const page=await browser.newPage({viewport:{width,height:844}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/artwork-failure-preview.html`);
  await page.waitForSelector('.album-cover-error');
  assert.equal(await page.locator('[data-artwork-status="error"]').count(),2);
  assert.equal(await page.locator('[data-artwork-status="absent"]').count(),1);
  assert.equal(await page.locator('button button').count(),0);
  assert.match(await page.locator('.album-cover-error').textContent(),/권한/);
  await page.waitForTimeout(700);
  assert.deepEqual(await page.evaluate(()=>window.artworkFailureTest.calls),{denied:1,absent:1});
  const boxes=await page.evaluate(()=>{const frame=document.querySelector('.album-cover-frame').getBoundingClientRect(),retry=document.querySelector('.album-cover-retry').getBoundingClientRect();return {frame:{x:frame.x,y:frame.y,width:frame.width,height:frame.height},retry:{x:retry.x,y:retry.y,width:retry.width,height:retry.height},overflow:document.documentElement.scrollWidth>innerWidth};});
  assert.equal(boxes.overflow,false);assert.equal(boxes.frame.width,boxes.frame.height);assert.ok(boxes.retry.x>=boxes.frame.x&&boxes.retry.y>=boxes.frame.y);assert.ok(boxes.retry.x+boxes.retry.width<=boxes.frame.x+boxes.frame.width+1);assert.ok(boxes.retry.y+boxes.retry.height<=boxes.frame.y+boxes.frame.height+1);
  if(process.env.ARTWORK_SCREENSHOT_DIR)await page.screenshot({path:`${process.env.ARTWORK_SCREENSHOT_DIR}/artwork-error-${width}.png`});
  await page.evaluate(()=>window.artworkFailureTest.recover());await page.getByRole('button',{name:'다시 불러오기'}).click();
  await page.waitForFunction(()=>[...document.querySelectorAll('.artwork img')].length===2&&[...document.querySelectorAll('.artwork img')].every(i=>i.naturalWidth===384));
  assert.equal(await page.locator('.album-cover-error').count(),0);assert.equal(await page.locator('[data-artwork-status="absent"]').count(),1);
  assert.deepEqual(await page.evaluate(()=>window.artworkFailureTest.calls),{denied:2,absent:1});assert.deepEqual(errors,[]);
  if(process.env.ARTWORK_SCREENSHOT_DIR)await page.screenshot({path:`${process.env.ARTWORK_SCREENSHOT_DIR}/artwork-recovered-${width}.png`});
  await page.close();
 }
 console.log(JSON.stringify({passed:true,missingAndFailureDistinct:true,authorizationNotRetriedAutomatically:true,explicitRetrySharedWithoutNavigation:true,nestedButtons:false,widths:[1180,390]}));
}finally{await browser?.close();await server.close();}
