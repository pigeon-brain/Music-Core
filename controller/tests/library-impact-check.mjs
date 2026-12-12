import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();
let browser;
try{
 browser=await chromium.launch({headless:true});
 for(const width of [1100,390]){
  const page=await browser.newPage({viewport:{width,height:844}}),errors=[];
  page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/library-impact-preview.html`);
  await page.getByRole('button',{name:'저장소 진단·누락 음원 확인'}).click();
  const section=page.getByRole('region',{name:'누락 음원의 연결 정보'});
  await section.waitFor();
  assert.deepEqual(await section.locator('dd').allTextContents(),['2곡','2개','4개']);
  assert.match(await section.textContent(),/1곡.*다른 파일/);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.screenshot({path:`/tmp/musiccore-library-impact-${width}.png`});
  for(const mode of ['scan_active','scan_incomplete','root_unverified']){
   await page.evaluate(mode=>window.impactTest.mode=mode,mode);
   await page.getByRole('button',{name:'상태 다시 확인'}).click();
   await section.getByRole('status').waitFor();
   assert.equal(await section.locator('dd').count(),0,'unavailable results must not display trustworthy counts');
  }
  for(const [mode,title] of [['check_timeout','음악 폴더의 응답을 기다리고 있습니다'],['check_busy','다른 저장소의 연결을 확인하고 있습니다']]){
   await page.evaluate(mode=>window.impactTest.mode=mode,mode);
   await page.getByRole('button',{name:'상태 다시 확인'}).click();
   await page.getByText(`연결 확인 · ${title}`,{exact:true}).waitFor();
   assert.equal(await section.locator('dd').count(),0);
   assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
   await page.screenshot({path:`/tmp/musiccore-library-${mode}-${width}.png`});
  }
  assert.ok((await page.evaluate(()=>window.impactTest.requests)).every(method=>method==='GET'));
  assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: scoped impact counts, alternate copy explanation, unavailable states, read-only requests and mobile layout.');
}finally{await browser?.close();await server.close();}
