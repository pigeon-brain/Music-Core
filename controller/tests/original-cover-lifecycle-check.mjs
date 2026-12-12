import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 const page=await browser.newPage({viewport:{width:1280,height:900}}),failures=[];
 page.on('pageerror',error=>failures.push(error.message));
 await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/original-cover-preview.html`);
 await page.getByRole('button',{name:'앨범 커버 열기',exact:true}).waitFor();
 const state=()=>page.evaluate(()=>({requests:window.originalCoverTest.requests.map(v=>({url:v.url,cache:v.cache,user:v.user,aborted:v.signal.aborted})),created:window.originalCoverTest.created,revoked:window.originalCoverTest.revoked}));
 const open=()=>page.getByRole('button',{name:'앨범 커버 열기',exact:true}).click();
 const loaded=()=>page.waitForFunction(()=>document.querySelector('.cover-lightbox img')?.naturalWidth===1600&&document.querySelector('.cover-lightbox .artwork')?.getAttribute('aria-busy')==='false');
 assert.equal((await state()).requests.length,0,'no original prefetched while closed');
 for(let i=0;i<3;i++){
  await open();await loaded();assert.equal((await state()).created.length,i+1);
  await page.keyboard.press('Escape');await page.locator('dialog').waitFor({state:'detached'});
  assert.equal(await page.locator('#open').evaluate(node=>node===document.activeElement),true);
  assert.equal((await state()).revoked.length,i+1);
 }
 await open();await loaded();
 await page.evaluate(()=>window.originalCoverTest.setAsset('second'));await loaded();
 await page.waitForFunction(()=>window.originalCoverTest.created.length===5);
 assert.equal((await state()).revoked.length,4,'asset switch releases old original');
 await page.evaluate(()=>window.originalCoverTest.setUser('other'));await loaded();
 await page.waitForFunction(()=>window.originalCoverTest.created.length===6);
 assert.equal((await state()).revoked.length,5,'account switch releases old original');
 await page.locator('.cover-lightbox img').click({button:'right'});
 await page.getByRole('menuitem',{name:'속성 · 태그',exact:true}).waitFor();
 await page.keyboard.press('Escape');assert.equal(await page.locator('dialog').count(),1,'Escape closes context menu first');
 await page.getByRole('button',{name:'커버 확대 닫기',exact:true}).click();
 await page.evaluate(()=>window.originalCoverTest.mode='pending');
 await open();await page.getByRole('status').waitFor();
 await page.waitForFunction(()=>window.originalCoverTest.pending.length===1);
 await page.keyboard.press('Escape');
 assert.equal((await state()).requests.at(-1).aborted,true,'close cancels in-flight original');
 await page.evaluate(()=>{window.originalCoverTest.pending.shift()();window.originalCoverTest.mode='ready';});
 await open();await loaded();assert.equal((await state()).created.length,7,'late response never allocates URL');
 await page.evaluate(()=>{window.originalCoverTest.mode='error';window.originalCoverTest.setAsset('error');});
 await page.getByRole('alert').waitFor();assert.equal(await page.locator('.cover-lightbox img').count(),0,'failure does not display thumbnail fallback');
 await page.evaluate(()=>window.originalCoverTest.mode='ready');
 await page.getByRole('button',{name:'다시 시도',exact:true}).click();await loaded();
 await page.getByRole('button',{name:'커버 확대 닫기',exact:true}).click();
 const result=await state();assert.deepEqual(new Set(result.created),new Set(result.revoked));
 assert.ok(result.requests.every(request=>request.url.endsWith('/artwork?size=0')&&request.cache==='no-store'&&request.aborted));
 assert.equal(await page.evaluate(async()=>{const cache=await import('/src/artworkCache.ts');return cache.artworkCacheStats().entries;}),0);
 assert.deepEqual(failures,[]);
 // Exercise the actual large-original canvas path at mobile and desktop sizes.
 for(const viewport of [{width:390,height:844},{width:1180,height:900}]){
  await page.setViewportSize(viewport);
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/original-cover-preview.html?large`);
  await open();
  await page.waitForFunction(()=>document.querySelector('.cover-lightbox canvas')?.width>0&&document.querySelector('.cover-lightbox .artwork')?.getAttribute('aria-busy')==='false');
  assert.equal(await page.locator('.cover-lightbox img').count(),0,'large original uses bounded decoder');
  const bounds=await page.locator('.cover-lightbox canvas').evaluate(canvas=>{
   const a=canvas.getBoundingClientRect(),b=canvas.parentElement.getBoundingClientRect();
   return {width:canvas.width,height:canvas.height,cx:Math.abs((a.left+a.right)-(b.left+b.right)),cy:Math.abs((a.top+a.bottom)-(b.top+b.bottom))};
  });
  assert.ok(bounds.width>0&&bounds.height>0&&bounds.cx<2&&bounds.cy<2,'original stays centered');
  await page.screenshot({path:`/tmp/musiccore-original-canvas-${viewport.width}.png`});
  await page.keyboard.press('Escape');
  const final=await state();assert.equal(final.requests.length,1);assert.ok(final.requests[0].url.endsWith('size=0'));
  assert.deepEqual(final.created,final.revoked);
 }
 assert.deepEqual(failures,[]);
 console.log('PASS: original dimensions, demand-only requests, repeat open, close/abort, late response, asset/account switch, retry, menu/Escape/focus, no thumbnail cache');
}finally{await browser?.close();await server.close();}
