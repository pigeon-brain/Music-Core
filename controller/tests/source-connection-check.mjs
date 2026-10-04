import assert from 'node:assert/strict';
import {createRequire} from 'node:module';import {createServer} from 'vite';
const require=createRequire(import.meta.url);const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});let browser;
try {
 await server.listen();browser=await chromium.launch({headless:true});const page=await browser.newPage({viewport:{width:1180,height:850}}),errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/source-connection-preview.html`);
 await page.getByRole('heading',{name:'사용할 음악 소스를 선택하세요'}).waitFor();
 assert.equal(await page.locator('.source-choice-grid button').count(),16);
 await page.screenshot({path:'../output/playwright/source-picker-95.png',fullPage:true});
 await page.getByRole('button',{name:'Jellyfin',exact:true}).click();
 await page.getByLabel('서버 주소').fill('https://music.example.com');await page.getByLabel('사용자 이름',{exact:true}).fill('listener');await page.getByLabel('비밀번호',{exact:true}).fill('fixture-secret');
 await page.getByRole('button',{name:'확인하고 연결'}).click();
 await page.waitForFunction(()=>window.sourceCalls.some(c=>c.action==='select'));
 const save=await page.evaluate(()=>window.sourceCalls.find(c=>c.action==='save').body);assert.equal(save.kind,'jellyfin');assert.equal(save.auth,'password');assert.equal(save.username,'listener');assert.equal(save.token,'fixture-secret');
 await page.getByRole('button',{name:'소스 변경'}).click();await page.getByRole('button',{name:'Google Drive',exact:true}).click();
 assert.equal(await page.getByLabel('액세스 토큰',{exact:true}).inputValue(),'');assert.equal(await page.getByLabel('서버 주소').inputValue(),'https://www.googleapis.com');assert.equal(await page.getByLabel('서버 주소').getAttribute('readonly'),'');
 assert.ok((await page.locator('.connection-form').innerText()).includes('토큰이 만료되면'));assert.equal(await page.getByLabel('사용자 이름',{exact:true}).count(),0);
 await page.setViewportSize({width:390,height:844});await page.getByRole('button',{name:'소스 변경'}).click();
 assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);await page.screenshot({path:'../output/playwright/source-picker-mobile-95.png',fullPage:true});
 await page.getByRole('button',{name:'Samba · SMB',exact:true}).click();await page.getByRole('button',{name:'공유 폴더 선택'}).waitFor();assert.equal(await page.locator('.connection-form').count(),0);
 assert.deepEqual(errors,[]);console.log('PASS source icons/selection, credential fields/save contract, source switch secret reset, cloud manual-token disclosure/canonical origin, mobile containment, mounted SMB path');
}finally {await browser?.close();await server.close();}
