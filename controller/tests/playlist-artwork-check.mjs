import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [1180,390]){
  const page=await browser.newPage({viewport:{width,height:844}}),errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/playlist-artwork-preview.html`);
  const state=()=>page.evaluate(()=>({calls:playlistArtworkTest.calls,artwork:playlistArtworkTest.artwork,peak:playlistArtworkTest.peak()}));
  const image=id=>page.waitForFunction(id=>document.querySelector(`[data-list="${id}"] img`)?.naturalWidth===384,id);
  await Promise.all([image('static'),image('sort')]);
  const empty=page.locator('[data-list="empty"]'),denied=page.locator('[data-list="denied"]');
  await empty.getByRole('img',{name:'조건에 맞는 곡이 없습니다.'}).waitFor();
  await denied.getByRole('img',{name:'재생목록 표지를 불러오지 못했습니다.'}).waitFor();
  assert.equal(await empty.locator('.lucide-list-music').count(),1);
  assert.equal(await denied.locator('.lucide-image-off').count(),1);
  const initial=await state();
  assert.deepEqual(initial.calls.map(row=>row.id).sort(),['denied','empty','sort']);
  assert.deepEqual(initial.artwork.sort(),['sorted-first','static-first']);
  const {aborted:_settledAbort,...firstQuery}=initial.calls.find(row=>row.id==='sort');
  assert.deepEqual(firstQuery,{
   id:'sort',user:'alpha',path:'/catalog/query',method:'POST',
   query:{query:'',rule:{kind:'condition',field:'genre',op:'eq',value:'sort'},sort_by:'total_play_count',
    descending:true,include_unavailable:false,offset:0,limit:1},
  });
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
  const geometry=await page.locator('[data-list="static"]').evaluate(card=>{const cover=card.querySelector('.playlist-card-cover').getBoundingClientRect();const title=card.querySelector('strong').getBoundingClientRect();return {width:cover.width,height:cover.height,gap:title.top-cover.bottom};});
  assert.ok(Math.abs(geometry.width-geometry.height)<1);assert.ok(geometry.gap>=12);
  if(process.env.PLAYLIST_ARTWORK_SCREENSHOT_DIR)
   await page.screenshot({path:`${process.env.PLAYLIST_ARTWORK_SCREENSHOT_DIR}/playlist-artwork-${width}.png`});
  await page.locator('[data-list="distant"]').scrollIntoViewIfNeeded();
  await image('distant');
  assert.equal((await state()).calls.filter(row=>row.id==='distant').length,1);
  await page.evaluate(()=>window.scrollTo(0,0));
  await page.waitForFunction(()=>scrollY===0);
  await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
  await page.evaluate(()=>playlistArtworkTest.reload());
  await page.waitForFunction(()=>playlistArtworkTest.calls.filter(row=>row.id==='sort').length===2);
  assert.equal((await state()).calls.filter(row=>row.id==='distant').length,1);
  await page.locator('[data-list="distant"]').scrollIntoViewIfNeeded();
  await image('distant');
  assert.equal((await state()).calls.filter(row=>row.id==='distant').length,2);
  await page.evaluate(()=>{window.scrollTo(0,0);playlistArtworkTest.setMode('deferred');});
  await page.waitForFunction(()=>playlistArtworkTest.pending().length===2);
  assert.deepEqual((await state()).calls.slice(-2).map(row=>row.id),['first','second']);
  await page.evaluate(()=>playlistArtworkTest.hideQueued());
  await page.locator('[data-list="queued"]').waitFor({state:'detached'});
  await page.evaluate(()=>{playlistArtworkTest.release('alpha:first');playlistArtworkTest.release('alpha:second');});
  await Promise.all([image('first'),image('second')]);
  assert.equal((await state()).calls.filter(row=>row.id==='queued').length,0);
  assert.equal((await state()).peak,2);
  await page.evaluate(()=>playlistArtworkTest.setMode('stale'));
  await page.waitForFunction(()=>playlistArtworkTest.pending().includes('alpha:stale'));
  await page.evaluate(()=>playlistArtworkTest.setUser('beta'));
  await page.waitForFunction(()=>playlistArtworkTest.pending().includes('beta:stale'));
  await page.evaluate(()=>playlistArtworkTest.release('beta:stale'));await image('stale');
  await page.evaluate(()=>playlistArtworkTest.release('alpha:stale'));
  await page.waitForFunction(()=>!playlistArtworkTest.pending().length);
  await page.evaluate(()=>new Promise(requestAnimationFrame));
  const final=await state();
  assert.equal(final.calls.find(row=>row.id==='stale'&&row.user==='alpha').aborted,true);
  assert.ok(final.artwork.includes('beta-stale'));
  assert.ok(!final.artwork.includes('alpha-stale'));
  await page.evaluate(()=>playlistArtworkTest.useAlternate());
  await page.waitForFunction(()=>playlistArtworkTest.pending().includes('alternate:stale'));
  assert.equal(await page.locator('[data-list="stale"] img').count(),0);
  await page.evaluate(()=>playlistArtworkTest.release('alternate:stale'));await image('stale');
  assert.ok((await state()).artwork.includes('alternate-stale'));
  assert.deepEqual(errors,[]);
  await page.close();
 }
 console.log('PASS: SMART rule/order availability and bounded first track, offscreen admission, two concurrent queries, queued cancellation, stale account response, same-account API switch, STATIC first track, distinct empty/error icons, mobile/desktop.');
}finally{await browser?.close();await server.close();}
