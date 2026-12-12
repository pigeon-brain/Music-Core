import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {writeFile} from 'node:fs/promises';
import {createServer} from 'vite';

// Run from controller with PLAYWRIGHT_MODULE pointing to an available runtime.
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen(); browser=await chromium.launch({headless:true});
  const errors=[],results=[];
  for (const [width,height] of [[1400,950],[960,800],[390,844]]) {
    if (process.env.DISC_TEST_WIDTH && Number(process.env.DISC_TEST_WIDTH)!==width) continue;
    const page=await browser.newPage({viewport:{width,height}});
    page.on('pageerror',error=>errors.push(error.message));
    await page.addInitScript(()=>localStorage.setItem('music-core.album-view','stack'));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?disc-stack`);
    // Navigate using the shared Controller, including its mobile drawer.
    if (width < 760) await page.getByRole('button',{name:'탐색 메뉴 열기',exact:true}).click();
    await page.locator('.sidebar nav').getByRole('button',{name:'앨범',exact:true}).click();
    const open=number=>page.getByRole('button',{name:`앨범 ${number}, 2개 디스크 보기`,exact:true}).click({position:{x:20,y:20}});
    await open('001');
    const panel=page.locator('.album-disc-popover'),rows=panel.locator('.album-disc-tracks li');
    await rows.first().waitFor();
    const cover=await panel.locator('.album-preview-cover>.artwork').boundingBox();
    assert.ok(cover.width >= (width <= 480 ? 56 : 60));
    const before=await panel.boundingBox();
    await page.evaluate(()=>{window.discDelay=550;window.discFrames=[];window.discObserve=true;
      const sample=()=>{if(!window.discObserve)return;const p=document.querySelector('.album-disc-popover'),b=p.getBoundingClientRect();
        window.discFrames.push({x:b.x,y:b.y,height:b.height,rows:p.querySelectorAll('.album-disc-tracks li').length});requestAnimationFrame(sample);};sample();});
    await panel.getByRole('tab',{name:'CD 2 65곡',exact:true}).click();
    await page.waitForFunction(()=>document.querySelector('.album-disc-summary strong')?.textContent==='CD 2');
    await page.evaluate(()=>window.discObserve=false);
    const frames=await page.evaluate(()=>window.discFrames);
    assert.ok(frames.length>4);
    assert.ok(frames.every(f=>f.rows===65),'CD switch emptied the track list');
    assert.ok(frames.every(f=>Math.abs(f.x-before.x)<1&&Math.abs(f.y-before.y)<1&&Math.abs(f.height-before.height)<1),'CD switch moved or resized the popover');
    assert.equal(await rows.first().locator('.album-disc-track-name').textContent(),'디스크 곡 66');
    const requests=await page.evaluate(()=>window.albumRequests);
    await panel.getByRole('tab',{name:'CD 1 65곡',exact:true}).click();
    await page.waitForFunction(()=>document.querySelector('.album-disc-summary strong')?.textContent==='CD 1');
    assert.equal(await page.evaluate(()=>window.albumRequests),requests,'Revisited disc fetched again');
    await page.keyboard.press('ArrowRight');
    await page.waitForFunction(()=>document.querySelector('.album-disc-summary strong')?.textContent==='CD 2');
    assert.equal(await panel.getByRole('tab',{name:'CD 2 65곡',exact:true}).evaluate(e=>e===document.activeElement),true);
    await page.keyboard.press('Escape'); await panel.waitFor({state:'detached'});
    await open('002'); await rows.first().waitFor();
    await page.evaluate(()=>window.discError=true);
    await panel.getByRole('tab',{name:'CD 2 15곡',exact:true}).click();
    try {await panel.getByRole('alert').waitFor({timeout:5000});}
    catch(error) {await page.screenshot({path:`../output/playwright/disc-failure-${width}.png`}); console.log(await panel.textContent());throw error;}
    assert.equal(await rows.count(),100,'Failure emptied the previous disc');
    assert.equal(await panel.locator('.album-disc-summary strong').textContent(),'CD 1');
    await page.evaluate(()=>window.discError=false);
    await panel.getByRole('button',{name:'다시 시도',exact:true}).click();
    await page.waitForFunction(()=>document.querySelector('.album-disc-summary strong')?.textContent==='CD 2');
    assert.equal(await rows.count(),15);
    // A slow uncached page must not overwrite the cached CD after rapid switching.
    await panel.getByRole('tab',{name:'CD 1 115곡',exact:true}).click();
    await panel.getByRole('button',{name:'다음 곡 페이지',exact:true}).click();
    await panel.getByRole('tab',{name:'CD 2 15곡',exact:true}).click();
    await page.waitForTimeout(650);
    assert.equal(await panel.locator('.album-disc-summary strong').textContent(),'CD 2');
    assert.equal(await rows.count(),15);
    const end=await panel.boundingBox();assert.ok(end.x>=0&&end.y>=0&&end.x+end.width<=width&&end.y+end.height<=height);
    await page.screenshot({path:`../output/playwright/disc-popover-${width}.png`});
    await page.mouse.click(width-4,4); await panel.waitFor({state:'detached'});
    results.push({width,height,coverWidth:cover.width,frames:frames.length,emptyFrames:frames.filter(f=>f.rows===0).length,maxMovement:Math.max(...frames.map(f=>Math.abs(f.y-before.y))),cachedRevisit:true,errorRetainedRows:true,staleRequestIgnored:true});
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?disc-stack&missing-cover`);
    if (width < 760) await page.getByRole('button',{name:'탐색 메뉴 열기',exact:true}).click();
    await page.locator('.sidebar nav').getByRole('button',{name:'앨범',exact:true}).click();
    await open('001');
    const missing=panel.locator('.album-preview-cover>.artwork[data-artwork-status="absent"]');
    await missing.locator('svg').waitFor();
    for(const name of ['CD 1 65곡','CD 2 65곡']){
      await panel.getByRole('tab',{name,exact:true}).click();
      await page.waitForFunction(label=>document.querySelector('.album-disc-summary strong')?.textContent===label,name.slice(0,4));
      const tile=await missing.boundingBox(),icon=await missing.locator('svg').boundingBox();
      assert.ok(icon.width>=22 && icon.height>=22);
      assert.ok(Math.abs(tile.x+tile.width/2-icon.x-icon.width/2)<1);
      assert.ok(Math.abs(tile.y+tile.height/2-icon.y-icon.height/2)<1);
      if(name.startsWith('CD 2'))assert.equal(await rows.first().locator('.album-disc-track-name').textContent(),'디스크 곡 66');
    }
    await page.close();
  }
  assert.deepEqual(errors,[]);
  await writeFile('../output/album-disc-popover-check.json',JSON.stringify({results,errors},null,2));
  console.log('Disc covers, stable pending layout, cached revisit, keyboard, error/retry, cancellation and outside close passed.');
} finally {await browser?.close();await server.close();}
