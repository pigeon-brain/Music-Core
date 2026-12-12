import assert from 'node:assert/strict';
import {createServer} from 'vite';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});const page=await browser.newPage({viewport:{width:1100,height:1000}});
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/album-edition-preview.html`);
 const apply=page.getByRole('button',{name:'확인한 발매판으로 분리'}),ack=page.getByRole('checkbox');
 await page.getByRole('radio').first().waitFor();assert.equal(await apply.isDisabled(),true);
 await page.getByRole('radio').first().check();assert.equal(await apply.isDisabled(),true);await ack.check();assert.equal(await apply.isEnabled(),true);
 assert.equal(await page.getByText('기존 앨범에 유지',{exact:true}).count(),2);await page.getByRole('button',{name:'다음 파일'}).click();await page.getByText('서로 다른 발매판의 곡 3').waitFor();await page.getByText('별도 앨범으로 이동',{exact:true}).waitFor();
 assert.ok(await page.evaluate(()=>editionTest.calls.some(c=>c.path.includes('offset=2&preview_revision=review-token'))));
 await page.screenshot({path:'/tmp/musiccore-edition-desktop.png',fullPage:true});
 await apply.click();assert.deepEqual(await page.evaluate(()=>editionTest.calls.find(c=>c.method==='POST').body),{preview_revision:'review-token',keep_musicbrainz_release_id:'11111111-1111-4111-8111-111111111111',acknowledge_shared_state:true});
 await page.getByRole('button',{name:'앨범 연결 다시 확인'}).click();await page.getByRole('radio').first().check();await ack.check();await page.evaluate(()=>editionTest.mode='conflict');await apply.click();await page.getByRole('alert').waitFor();assert.equal(await page.getByRole('radio').count(),0);
 await page.getByRole('button',{name:'다시 확인',exact:true}).click();await page.getByRole('radio').first().waitFor();assert.equal(await ack.isChecked(),false);assert.equal(await apply.isDisabled(),true);
 await page.setViewportSize({width:360,height:800});await page.screenshot({path:'/tmp/musiccore-edition-mobile.png',fullPage:true});assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
 await page.evaluate(()=>editionTest.mode='delayed');await page.getByRole('radio').first().check();await ack.check();await apply.click();await page.waitForFunction(()=>typeof finishEditionApply==='function');
 const before=await page.evaluate(()=>editionTest.changed);await page.evaluate(()=>switchEditionAsset());await page.getByRole('radio').first().waitFor();await page.evaluate(()=>finishEditionApply());await page.waitForTimeout(80);assert.equal(await page.evaluate(()=>editionTest.changed),before);assert.equal(await page.evaluate(()=>editionTest.busy),false);
 await page.evaluate(()=>editionTest.mode='blocked');await page.getByRole('button',{name:'앨범 연결 다시 확인'}).click();await page.getByText('먼저 확인할 정보가 있습니다').waitFor();assert.equal(await apply.count(),0);
 console.log('PASS: explicit selection, acknowledgement, revision paging, exact apply payload, conflict review reset, mobile overflow, blocked evidence, stale apply scope');
}finally{await browser?.close();await server.close();}
