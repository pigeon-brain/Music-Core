import {createRequire} from 'node:module';
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
const require=createRequire(import.meta.url);
const {createServer}=await import(require.resolve('vite'));
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});await server.listen();await mkdir('../.local/artist-review',{recursive:true});
let browser;
try{
 browser=await chromium.launch({headless:true});const page=await browser.newPage({viewport:{width:1180,height:1000}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/artist-review-preview.html`);
 await page.locator('.review-candidate').first().waitFor();assert.equal(await page.locator('.review-candidate').count(),3);
 await page.screenshot({path:'../.local/artist-review/desktop.png',fullPage:true});
 await page.getByRole('button',{name:'같은 표기 · 서로 다른 ID',exact:true}).click();await page.waitForTimeout(250);assert.equal(await page.locator('.review-candidate').count(),1);
 await page.getByRole('button',{name:'Blue Hour 참여 곡 확인',exact:true}).click();assert.equal(await page.getByLabel('열린 아티스트').textContent(),'Blue Hour');
 await page.getByRole('button',{name:'전체',exact:true}).click();await page.getByLabel('검토할 아티스트 검색').fill('missing');await page.getByRole('heading',{name:'조건에 맞는 후보가 없습니다'}).waitFor();
 await page.getByRole('button',{name:'검색 조건 지우기'}).click();await page.locator('.review-candidate').first().waitFor();
 await page.setViewportSize({width:360,height:780});await page.locator('.review-evidence summary').first().click();
 assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
 await page.screenshot({path:'../.local/artist-review/mobile.png',fullPage:true});
 await page.getByLabel('검토할 아티스트 검색').fill('error');await page.getByRole('alert').waitFor();assert.equal(await page.locator('.review-empty').count(),0);
 await page.getByRole('button',{name:'검색어 지우기'}).click();await page.locator('.review-candidate').first().waitFor();assert.deepEqual(errors,[]);
 console.log('Review UI: filters, details, navigation, empty/error recovery, 360px overflow checks passed.');
}finally{await browser?.close();await server.close();}
