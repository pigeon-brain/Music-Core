import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {mkdir} from 'node:fs/promises';
import {createServer} from 'vite';

const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
const scenes=[['basic','기본형'],['cover','커버 집중형'],['flow','가사·정보형']];
const screenshots=process.env.PLAYER_SCREENSHOTS;
let browser;
try {
  await server.listen();
  browser=await chromium.launch({headless:true});
  if(screenshots)await mkdir(screenshots,{recursive:true});
  const failures=[];
  for(const [width,height] of [[1440,1000],[960,800],[390,844],[320,740]]) {
    const page=await browser.newPage({viewport:{width,height},reducedMotion:'reduce'});
    page.on('pageerror',error=>failures.push(error.message));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?long-metadata`);
    await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
    await page.locator('.playing-album-list li').first().waitFor();
    for(const [id,label] of scenes) {
      await page.getByRole('button',{name:label,exact:true}).click();
      await page.locator(`.scene-${id}`).waitFor();
      assert.equal(await page.locator('.now-playing-sheet a[href*="third-party"]').count(),0);
      assert.equal(await page.getByRole('heading',{name:'앨범 수록곡',exact:true}).count(),0);
      await page.locator('.now-playing-details').scrollIntoViewIfNeeded();
      await page.locator('.now-playing-artist-artwork').waitFor();
      const geometry=await page.evaluate(()=>{
        const scroll=document.querySelector('.now-playing-scroll');
        const boxes=[...document.querySelectorAll('.now-playing-detail-name,.player-scene-info .player-metadata-link,.playing-song-info h2')].map(node=>{
          const box=node.getBoundingClientRect();
          const parent=node.closest('.now-playing-detail-card,.player-scene-info').getBoundingClientRect();
          return {text:node.textContent.slice(0,40),inside:box.left>=parent.left-1&&box.right<=parent.right+1};
        });
        return {overflow:scroll.scrollWidth-scroll.clientWidth,boxes};
      });
      assert.ok(geometry.overflow<=1,`${width}/${id}: scroll overflow ${geometry.overflow}`);
      assert.deepEqual(geometry.boxes.filter(box=>!box.inside),[],`${width}/${id}: names exceed their cards`);
      assert.ok(await page.evaluate(()=>{const node=document.querySelector('.expanded-artist');return node.clientHeight<=parseFloat(getComputedStyle(node).lineHeight)*2+1;}),'artist line stays within two lines');
      assert.equal(await page.locator('.now-playing-credits li').count(),2,'same person has one row with both roles');
      if(screenshots&&width===1440&&id==='cover')await page.screenshot({path:`${screenshots}/details-long-cover.png`});
      await page.evaluate(()=>document.querySelector('.now-playing-scroll').scrollTo({top:0,behavior:'instant'}));
      if(width===1440&&id==='basic') {
        const geometry=await page.evaluate(()=>({cover:document.querySelector('.player-scene-cover').getBoundingClientRect().toJSON(),list:document.querySelector('.album-tracks-card').getBoundingClientRect().toJSON(),info:document.querySelector('.player-scene-info').getBoundingClientRect().toJSON()}));
        assert.ok(geometry.cover.width>360,'basic cover is larger');
        assert.ok(geometry.list.top<geometry.cover.bottom,'list starts beside cover');
        assert.ok(geometry.list.top-geometry.info.bottom<40,'list follows metadata');
      }
      if(screenshots&&(width===1440||width===390))await page.screenshot({path:`${screenshots}/long-${id}-${width}.png`});
      if(width===960) {
        await page.locator('.now-playing-sheet').getByRole('button',{name:'재생목록',exact:true}).click();
        await page.locator('.queue-panel').waitFor();
        assert.ok(await page.evaluate(()=>{const node=document.querySelector('.now-playing-scroll');return node.scrollWidth<=node.clientWidth+1;}),'queue width does not force horizontal overflow');
        await page.getByRole('button',{name:'재생목록 닫기',exact:true}).click();
      }
    }
    await page.close();
  }
  if(screenshots) {
    const page=await browser.newPage({viewport:{width:1440,height:1000},reducedMotion:'reduce'});
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html`);
    await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
    await page.locator('.player-scene-cover img').waitFor();
    for(const [id,label] of scenes) {
      await page.getByRole('button',{name:label,exact:true}).click();
      await page.screenshot({path:`${screenshots}/${id}-1440.png`});
    }
    await page.close();
  }
  assert.deepEqual(failures,[]);
  console.log('PASS: three scenes, long unbroken titles/credits/albums, 1440/960/390/320px, queue, larger cover, raised list, consolidated roles');
} finally {await browser?.close();await server.close();}
