import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [1100,360]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html`);
  await page.waitForFunction(()=>document.querySelector('.shell'));
  await page.addStyleTag({content:'.unified-search{min-height:1200px}'});await page.keyboard.press('Control+k');const input=page.getByRole('searchbox',{name:'곡, 앨범, 아티스트 검색'});await input.waitFor();
  await input.fill('001');await page.getByText('검색이 끝났습니다.',{exact:true}).waitFor();
  const album=page.getByRole('region',{name:'앨범 검색 결과'});assert.match(await album.textContent(),/앨범 001/);
  await input.press('ArrowDown');assert.equal(await page.locator('[data-search-result]').first().evaluate(el=>el===document.activeElement),true);
  await page.keyboard.press('Enter');await page.waitForFunction(()=>window.lastCommand?.action==='replace');
  assert.equal(await page.getByRole('region',{name:'곡 검색 결과'}).locator('li').count(),1);
  await page.getByRole('button',{name:'곡 앨범 001 다음 재생에 추가',exact:true}).click();await page.waitForFunction(()=>window.lastCommand?.action==='insert_next');
  await page.evaluate(()=>{document.querySelector('.unified-search').style.minHeight='1200px';window.scrollTo(0,300);});await album.evaluate(el=>el.addEventListener('click',()=>{window.searchScrollBeforeOpen=window.scrollY;},{capture:true,once:true}));
  await album.getByRole('button',{name:/앨범 001/}).click();await page.locator('.page-heading h1').filter({hasText:'앨범 001'}).waitFor();
  const scroll=await page.evaluate(()=>window.searchScrollBeforeOpen);await page.goBack();await input.waitFor();await page.getByText('검색이 끝났습니다.',{exact:true}).waitFor();assert.equal(await input.inputValue(),'001');
  await page.waitForFunction(y=>Math.abs(window.scrollY-y)<3,scroll,{timeout:3000}).catch(async error=>{console.error({width,expected:scroll,actual:await page.evaluate(()=>({y:scrollY,height:document.documentElement.scrollHeight,view:innerHeight}))});throw error;});
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.evaluate(()=>window.scrollTo(0,0));await page.addStyleTag({content:'.unified-search{min-height:0!important}'});await page.screenshot({path:`/tmp/musiccore-unified-search-${width}.png`,fullPage:true});
  await page.getByRole('button',{name:'앨범 검색 결과 더 보기'}).click();await page.getByRole('textbox',{name:'앨범 검색',exact:true}).waitFor();assert.equal(await page.getByRole('textbox',{name:'앨범 검색',exact:true}).inputValue(),'001');
  assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: actual app search shortcut, keyboard playback, next queue action, album return query/scroll, more-results query, mobile layout');
}finally{await browser?.close();await server.close();}
