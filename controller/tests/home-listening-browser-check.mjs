import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:900}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html`);
  await page.getByRole('tab',{name:'처음 듣기'}).waitFor();
  assert.equal(await page.getByRole('tab',{name:'처음 듣기'}).getAttribute('aria-selected'),'true');
  await page.waitForFunction(()=>smartRequests.some(r=>r.sort_by==='added_at'&&r.rule?.children?.[1]?.value===0));
  assert.equal(await page.locator('.home-extra-mixes').getAttribute('open'),null);
  await page.getByRole('tab',{name:'다시 듣기'}).click();
  await page.waitForFunction(()=>smartRequests.at(-1)?.rule?.children?.[1]?.kind==='any');
  assert.equal(await page.evaluate(()=>window.lastCommand),undefined);
  await page.screenshot({path:`/tmp/musiccore-home-listening-${width}.png`,fullPage:true});
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await page.locator('.home-taste-actions').getByRole('button',{name:'모두 보기'}).click();
  await page.waitForFunction(()=>smartRequests.at(-1)?.limit>6&&smartRequests.at(-1)?.rule?.children?.[0]?.field==='favorite');
  assert.equal(await page.evaluate(()=>window.lastCommand),undefined);
  assert.deepEqual(errors,[]);
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html?playing`);
  await page.getByRole('button',{name:/이 곡과 비슷한 음악/}).click();
  await page.getByText('선택한 곡: 곡 앨범 001',{exact:true}).waitFor();
  assert.equal(await page.getByRole('button',{name:/곡 기반 라디오/}).getAttribute('aria-pressed'),'true');
  assert.equal(await page.evaluate(()=>window.lastCommand),undefined);
  await page.close();
 }
 console.log('PASS home listening shortcuts at 360/1100: rules, navigation, no playback mutation, collapsed mixes, no overflow');
}finally{await browser?.close();await server.close();}
