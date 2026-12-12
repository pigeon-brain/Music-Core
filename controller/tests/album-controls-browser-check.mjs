import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html`);await page.waitForFunction(()=>document.querySelector('.shell'));
  await page.keyboard.press('Control+k');await page.getByRole('searchbox').fill('001');await page.getByRole('button',{name:'앨범 검색 결과 더 보기'}).click();
  const toggle=page.getByRole('button',{name:'필터·페이지',exact:true});
  if(width===360){await toggle.waitFor();assert.equal(await page.getByRole('combobox',{name:'필터 추가',exact:true}).isVisible(),false);await page.screenshot({path:'/tmp/musiccore-album-controls-360.png',fullPage:true});await toggle.click();}
  else assert.equal(await toggle.isVisible(),false);
  await page.getByRole('combobox',{name:'필터 추가',exact:true}).selectOption('favorite');await page.getByRole('combobox',{name:'좋아요 필터',exact:true}).selectOption('true');
  await page.getByRole('combobox',{name:'앨범 정렬',exact:true}).selectOption('title');
  if(width===360){await page.getByRole('button',{name:'필터·페이지 · 1개 적용',exact:true}).click();assert.equal(await page.getByRole('combobox',{name:'좋아요 필터',exact:true}).isVisible(),false);}
  assert.equal(await page.getByRole('textbox',{name:'앨범 검색',exact:true}).inputValue(),'001');
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: mobile collapsed controls, active filter count, search/sort retained, desktop controls visible, no overflow');
}finally{await browser?.close();await server.close();}
