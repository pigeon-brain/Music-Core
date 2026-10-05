import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {writeFile} from 'node:fs/promises';
import {createServer} from 'vite';
const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen();browser=await chromium.launch({headless:true});
  const results=[],errors=[];
  for (const [width,height] of [[1400,900],[390,844]]) {
    const page=await browser.newPage({viewport:{width,height},...(width<760?{isMobile:true,hasTouch:true}:{})});
    page.on('pageerror',error=>errors.push(error.message));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/album-controls-preview.html`);
    for (const group of [page.locator('.inline-preferences .rating-stars'),page.locator('.track-preferences .rating-stars')]) {
      await group.getByRole('button').first().waitFor();
      for (const starIndex of [0,2,4]) {
        const star=group.locator('.rating-star').nth(starIndex),box=await star.locator('.rating-outline path').evaluate(node=>node.getBoundingClientRect().toJSON());
        for (const [fraction,expected] of [[.1,starIndex],[.21,starIndex+.5],[.5,starIndex+.5],[.79,starIndex+.5],[.9,starIndex+1]]) {
          await page.mouse.move(box.x+box.width*fraction,box.y+box.height/2);
          assert.match(await group.getAttribute('class'),/is-previewing/);
          const fill=group.locator('.rating-fill').nth(starIndex);
          await page.waitForFunction(element=>Math.abs(Number(getComputedStyle(element).opacity)-.48)<.01,await fill.elementHandle());
          assert.ok(Math.abs(Number(await fill.evaluate(e=>getComputedStyle(e).opacity))-.48)<.01);
          const target=star.locator('.rating-zone').nth(fraction<.2?0:fraction<.8?1:2);
          assert.match(await target.getAttribute('aria-label'),new RegExp(`별점 ${expected}점$`));
          // Verify actual mouse hit testing, rather than programmatically clicking a zone.
          await page.mouse.click(box.x+box.width*fraction,box.y+box.height/2);
          try {await page.waitForFunction(({selector,score})=>document.querySelector(selector)?.getAttribute('aria-label')===`별점 ${score}점`,{selector:await group.evaluate(e=>e.closest('.inline-preferences')?'.inline-preferences .rating-stars':'.track-preferences .rating-stars'),score:expected},{timeout:2500});}
          catch (error) {console.log({width,starIndex,fraction,expected,actual:await group.getAttribute('aria-label'),zones:await star.locator('button').evaluateAll(items=>items.map(e=>({label:e.getAttribute('aria-label'),x:e.getBoundingClientRect().x,width:e.getBoundingClientRect().width})))});await page.screenshot({path:'../output/playwright/album-controls-failure.png'});throw error;}
          // Click again restores the existing toggle-to-clear behavior.
          if(expected) {await page.mouse.click(box.x+box.width*fraction,box.y+box.height/2);await page.waitForFunction(selector=>document.querySelector(selector)?.getAttribute('aria-label')==='별점 0점',await group.evaluate(e=>e.closest('.inline-preferences')?'.inline-preferences .rating-stars':'.track-preferences .rating-stars'));}
        }
      }
      const last=await group.locator('.rating-outline path').last().evaluate(node=>node.getBoundingClientRect().toJSON());
      await page.mouse.click(last.right+2,last.y+last.height/2);
      await page.waitForFunction(selector=>document.querySelector(selector)?.getAttribute('aria-label')==='별점 5점',await group.evaluate(e=>e.closest('.inline-preferences')?'.inline-preferences .rating-stars':'.track-preferences .rating-stars'));
      await page.mouse.move(width-10,10);
      await group.evaluate(e=>e.querySelector('button')?.blur());
      assert.doesNotMatch(await group.getAttribute('class'),/is-previewing/);
    }
    if(process.env.RATING_ONLY){results.push({width,ratingZones:30});await page.close();continue;}
    await page.getByRole('button',{name:'곡 선택 열기',exact:true}).click();
    const panel=page.getByRole('dialog'),rows=panel.locator('.album-preview-tracks li');
    await rows.first().waitFor();
    assert.equal(await page.evaluate(()=>window.controlCalls.length),0);
    await panel.getByRole('checkbox',{name:'전체 선택',exact:true}).check();
    assert.equal(await page.evaluate(()=>window.controlCalls.length),0,'Selecting a song played it');
    await panel.getByRole('button',{name:'선택한 곡 Next',exact:true}).click();
    assert.deepEqual(await page.evaluate(()=>window.controlCalls[0]),{action:'insert_next',source:{asset_ids:['song-1','song-2','song-3']}});
    for (const [mode,action] of [['Next','insert_next'],['Last','append']]) {
      const button=panel.getByRole('button',{name:`선택한 곡 ${mode}`,exact:true}),box=await button.boundingBox();
      const before=await page.evaluate(()=>window.controlCalls.length);
      await page.evaluate(()=>{window.savedRandom=Math.random;Math.random=()=>0;});
      await page.mouse.move(box.x+box.width/2,box.y+box.height/2);await page.mouse.down();await page.waitForTimeout(650);await page.mouse.up();
      await page.waitForTimeout(100);
      assert.equal(await page.evaluate(()=>window.controlCalls.length),before+1,'Hold submitted twice');
      assert.deepEqual(await page.evaluate(()=>window.controlCalls.at(-1)),{action,source:{asset_ids:['song-2','song-3','song-1']}});
      await page.evaluate(()=>Math.random=window.savedRandom);
    }
    if(width<760){
      const cdp=await page.context().newCDPSession(page),button=await panel.getByRole('button',{name:'선택한 곡 Last',exact:true}).boundingBox(),before=await page.evaluate(()=>window.controlCalls.length);
      await page.evaluate(()=>{window.savedRandom=Math.random;Math.random=()=>0;});
      await cdp.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:[{x:button.x+button.width/2,y:button.y+button.height/2}]});
      await page.waitForTimeout(650);await cdp.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]});await page.waitForTimeout(100);
      assert.equal(await page.evaluate(()=>window.controlCalls.length),before+1);
      assert.deepEqual(await page.evaluate(()=>window.controlCalls.at(-1).source.asset_ids),['song-2','song-3','song-1']);
      await page.evaluate(()=>Math.random=window.savedRandom);await cdp.detach();
    }
    const next=await panel.getByRole('button',{name:'선택한 곡 Next',exact:true}).boundingBox(),before=await page.evaluate(()=>window.controlCalls.length);
    await page.mouse.move(next.x+next.width/2,next.y+next.height/2);await page.mouse.down();await page.mouse.move(width-10,10);await page.waitForTimeout(600);await page.mouse.up();
    assert.equal(await page.evaluate(()=>window.controlCalls.length),before,'Cancelled hold submitted');
    const box=await panel.boundingBox();assert.ok(box.x>=0&&box.y>=0&&box.x+box.width<=width&&box.y+box.height<=height);
    assert.ok(box.width<=520&&box.height<350);
    assert.equal(await panel.locator('.pagination').count(),0);
    assert.ok(await panel.evaluate(e=>e.scrollWidth<=e.clientWidth));
    await page.screenshot({path:`../output/playwright/album-controls-${width}.png`});
    await page.keyboard.press('Escape');await panel.waitFor({state:'detached'});
    await page.getByRole('button',{name:'곡 선택 열기',exact:true}).click();await rows.first().waitFor();
    await page.mouse.click(width-5,5);await panel.waitFor({state:'detached'});
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/album-controls-preview.html?count=130`);
    await page.getByRole('button',{name:'곡 선택 열기',exact:true}).click();await rows.first().waitFor();
    await panel.getByRole('button',{name:'다음',exact:true}).click();
    await page.waitForFunction(()=>document.querySelector('.album-preview-track-name')?.textContent==='Great Days — 101');
    assert.equal(await rows.count(),30);
    await page.keyboard.press('Escape');await panel.waitFor({state:'detached'});
    results.push({width,ratingZones:30,holdNext:true,holdLast:true,holdOnce:true,cancelledHold:true,paging:true});
    await page.close();
  }
  assert.deepEqual(errors,[]);
  await writeFile(`../output/${process.env.RATING_ONLY?'rating-controls':'album-controls'}-verified.json`,JSON.stringify({results,pageErrors:errors},null,2));
  console.log(JSON.stringify(results));
} finally {await browser?.close();await server.close();}
