import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {mkdir} from 'node:fs/promises';
import {createServer} from 'vite';

const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen();
  browser=await chromium.launch({headless:true});
  const failures=[];
  for(const width of [1440,960,390,320]) {
    const page=await browser.newPage({viewport:{width,height:1000},reducedMotion:'reduce'});
    page.on('pageerror',error=>failures.push(error.message));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html`);
    const volumeWidth=await page.locator('.core-player input[aria-label="음량"]').evaluate(node=>node.getBoundingClientRect().width);
    assert.ok(volumeWidth>=80&&volumeWidth<=110,`${width}: dock volume ${volumeWidth}px`);
    await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
    const group=page.locator('.now-playing-sheet .rating-stars').first();
    await group.locator('button').first().waitFor();
    const stars=group.locator('.rating-star');
    const boxes=await stars.evaluateAll(nodes=>nodes.map(node=>({target:node.getBoundingClientRect().toJSON(),glyph:node.querySelector('.rating-outline path').getBoundingClientRect().toJSON()})));
    assert.ok(boxes[1].target.x-boxes[0].target.x<=28,'star centers stay close');
    const fullVolumeWidth=await page.locator('.now-playing-sheet input[aria-label="음량"]').evaluate(node=>node.getBoundingClientRect().width);
    assert.ok(fullVolumeWidth>=80&&fullVolumeWidth<=110,`${width}: expanded volume ${fullVolumeWidth}px`);
    for(let i=0;i<boxes.length;i++) {
      const {glyph,target}=boxes[i];
      for(const [fraction,score] of [[.1,i],[.21,i+.5],[.5,i+.5],[.79,i+.5],[.81,i+1]]) {
        await page.mouse.move(glyph.x+glyph.width*fraction,target.y+target.height/2);
        assert.equal(await group.locator('small').textContent(),`${score}점`,`${width}: star ${i+1} at ${fraction}`);
        assert.equal(await group.locator('.rating-fill').first().evaluate(node=>getComputedStyle(node).opacity),'0.48','hover is a faint preview');
      }
    }
    const {glyph,target}=boxes[4];
    for(const [x,expected] of [[glyph.x+glyph.width*.81,5],[glyph.x+glyph.width+2,0],[glyph.x+glyph.width+2,5]]) {
      await page.mouse.click(x,target.y+target.height/2);
      await page.waitForFunction(score=>window.lastPreferencePatch?.rating===score,expected);
      await page.waitForFunction(score=>document.querySelector('.now-playing-sheet .rating-stars')?.getAttribute('aria-label')===`별점 ${score}점`,expected);
      assert.equal(await group.getAttribute('aria-label'),`별점 ${expected}점`);
    }
    await group.getByRole('button',{name:'별점 4.5점',exact:true}).press('Enter');
    await page.waitForFunction(()=>window.lastPreferencePatch?.rating===4.5);
    await page.mouse.move(0,0);
    await page.getByRole('button',{name:'재생 화면 닫기',exact:true}).focus();
    assert.equal(await group.locator('small').textContent(),'4.5점','leaving preview shows the saved score');
    if(process.env.PLAYER_SCREENSHOTS&&width===1440) {
      await mkdir(process.env.PLAYER_SCREENSHOTS,{recursive:true});
      await page.screenshot({path:`${process.env.PLAYER_SCREENSHOTS}/rating-volume-${width}.png`});
    }
    await page.close();
  }
  assert.deepEqual(failures,[]);
  console.log('PASS: 1440/960/390/320px volume width, compact star spacing, glyph-based 20/60/20 boundaries, 5-star outer margin, keyboard and hover');
} finally {await browser?.close();await server.close();}
