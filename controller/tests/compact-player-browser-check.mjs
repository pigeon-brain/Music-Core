import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:850}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html`);const footer=page.locator('footer.core-player');await footer.waitFor();
  assert.equal(await footer.getByRole('button',{name:'다음 곡',exact:true}).isVisible(),true);
  assert.equal(await footer.getByRole('button',{name:'셔플',exact:true}).isVisible(),width>760);
  if(width===360){assert.ok((await footer.boundingBox()).height<=100);await page.screenshot({path:'/tmp/musiccore-compact-player-360.png',fullPage:true});}
  await footer.getByRole('button',{name:'재생 화면 열기'}).click();
  const expanded=page.locator('.now-playing-sheet');await expanded.waitFor();
  assert.equal(await expanded.getByRole('button',{name:'셔플',exact:true}).isVisible(),true);
  assert.equal(await expanded.getByRole('slider',{name:'음량',exact:true}).isVisible(),true);
  assert.equal(await expanded.getByRole('button',{name:'이전 곡',exact:true}).isVisible(),true);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: mobile footer under100px, core controls visible, all expanded controls retained, desktop unchanged');
}finally{await browser?.close();await server.close();}
