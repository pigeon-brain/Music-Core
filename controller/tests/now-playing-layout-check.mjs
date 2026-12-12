import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {mkdir} from 'node:fs/promises';
import {createServer} from 'vite';

const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
const scenes=[['basic','기본형'],['cover','커버 집중형'],['flow','가사·정보형']];
const screenshots=process.env.PLAYER_SCREENSHOTS;
async function selectScene(page,label){
  await page.getByRole('button',{name:'레이아웃',exact:true}).click();
  await page.getByRole('menuitemradio',{name:label,exact:true}).click();
}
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
    if(width<=390){
      const footer=page.locator('.core-player');
      const transport=footer.getByRole('group',{name:'재생 조작',exact:true});
      await transport.getByRole('button',{name:'이전 곡',exact:true}).waitFor();
      const names=await transport.getByRole('button').evaluateAll(nodes=>nodes.map(node=>node.getAttribute('aria-label')));
      assert.equal(names[0],'이전 곡');
      assert.match(names[1],/^(재생|일시 정지)$/);
      assert.equal(names[2],'다음 곡');
      assert.equal(names.length,3);
      for(const name of names){
        const button=footer.getByRole('button',{name,exact:true});
        await button.waitFor();
        assert.ok((await button.boundingBox()).width>=44);
      }
    }
    await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
    await page.locator('.playing-album-list li').first().waitFor();
    for(const [id,label] of scenes) {
      await selectScene(page,label);
      await page.locator(`.scene-${id}`).waitFor();
      const actions=page.locator('.lyrics-card .lyrics-actions');
      await actions.getByRole('button',{name:/^싱크/}).waitFor();
      const lyricsFit=await actions.evaluate(group=>{
        const bounds=group.getBoundingClientRect();
        const luma=color=>color.match(/[\d.]+/g).slice(0,3).map(Number).map(value=>value/255)
          .map(value=>value<=.04045?value/12.92:((value+.055)/1.055)**2.4)
          .reduce((sum,value,index)=>sum+value*[.2126,.7152,.0722][index],0);
        return [...group.querySelectorAll('button')].every(button=>{
          const box=button.getBoundingClientRect(),style=getComputedStyle(button);
          const light=[luma(style.color),luma(style.backgroundColor)].sort((a,b)=>a-b);
          return box.height>=44&&box.left>=bounds.left-1&&box.right<=bounds.right+1&&
            button.scrollWidth<=button.clientWidth+1&&(light[1]+.05)/(light[0]+.05)>=4.5;
        });
      });
      assert.ok(lyricsFit,`${width}/${id}: lyrics actions fit`);
      if(screenshots&&width===390&&id==='cover'){
        await actions.scrollIntoViewIfNeeded();
        await actions.screenshot({path:`${screenshots}/lyrics-actions-390.png`});
      }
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
  for(const [width,height] of [[360,800],[640,360],[780,360],[1280,800]]) {
    const page=await browser.newPage({viewport:{width,height},reducedMotion:'reduce'});
    page.on('pageerror',error=>failures.push(error.message));
    const recommendationEnabled=width===780;
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?long-metadata${recommendationEnabled?'&recommendation-enabled':''}`);
    const openPlayer=page.getByRole('button',{name:'재생 화면 열기',exact:true});
    const queue=page.locator('.queue-panel');
    const trigger=page.getByRole('button',{name:'재생목록',exact:true});
    const close=queue.getByRole('button',{name:'재생목록 닫기',exact:true});
    if(width>760){
      await trigger.focus();
      await page.keyboard.press('Enter');
      await close.waitFor();
      await page.keyboard.press('Shift+Tab');
      assert.ok(await queue.getByRole('button',{name:'재생목록 검색',exact:true}).evaluate(node=>node===document.activeElement));
      await page.keyboard.press('Shift+Tab');
      assert.ok(await trigger.evaluate(node=>node===document.activeElement),'visible transport keeps the queue open');
      await close.focus();
      await page.keyboard.press('Escape');
      await queue.waitFor({state:'detached'});
      assert.ok(await trigger.evaluate(node=>node===document.activeElement),'Escape returns focus to the footer opener');
    }

    await openPlayer.click();
    const sheet=page.getByRole('dialog',{name:'지금 재생',exact:true});
    await sheet.waitFor();
    await selectScene(page,'가사·정보형');
    await trigger.focus();
    await page.keyboard.press('Enter');
    await close.waitFor();
    if(height===360) {
      const recommendation=queue.getByRole('switch',{name:'자동 추천',exact:true});
      assert.equal(await recommendation.getAttribute('aria-checked'),String(recommendationEnabled));
      const contrast=await recommendation.evaluate(node=>{
        const style=getComputedStyle(node);
        const luminance=(color)=>color.match(/\d+/g).slice(0,3).map(value=>Number(value)/255)
          .map(value=>value<=.04045?value/12.92:((value+.055)/1.055)**2.4)
          .reduce((sum,value,index)=>sum+value*[.2126,.7152,.0722][index],0);
        const colors=[luminance(style.color),luminance(style.backgroundColor)];
        return (Math.max(...colors)+.05)/(Math.min(...colors)+.05);
      });
      assert.ok(contrast>=4.5,`${width}: dark queue switch contrast ${contrast.toFixed(2)}`);
      await queue.locator('.queue-entries li').first().waitFor();
      const visibleHeight=await queue.locator('.queue-panel-body').evaluate(body=>{
        const viewport=body.getBoundingClientRect();
        return Math.max(0,...[...body.querySelectorAll('.queue-entries li')].map(row=>{
          const bounds=row.getBoundingClientRect();
          return Math.min(bounds.bottom,viewport.bottom)-Math.max(bounds.top,viewport.top);
        }));
      });
      assert.ok(visibleHeight>=44,`${width}: a queue row remains visible on open (${visibleHeight}px)`);
      if(screenshots)await page.screenshot({path:`${screenshots}/queue-landscape-${width}.png`});
      await queue.getByRole('button',{name:'현재 곡 위치',exact:true}).click();
      await page.waitForFunction(()=>{
        const viewport=document.querySelector('.queue-panel-body'), row=viewport?.querySelector('.queue-entries [aria-current="true"]');
        if(!viewport||!row)return false;
        const box=viewport.getBoundingClientRect(), item=row.getBoundingClientRect();
        return Math.min(item.bottom,box.bottom)-Math.max(item.top,box.top)>=Math.min(item.height,44)-1;
      });
    }
    await close.focus();
    await page.keyboard.press('Escape');
    await queue.waitFor({state:'detached'});
    assert.ok(await trigger.evaluate(node=>node===document.activeElement),'Escape returns focus to the expanded opener');
    await page.keyboard.press('Enter');
    await close.waitFor();
    for(let i=0;i<12&&await queue.count();i++) {
      await page.keyboard.press('Shift+Tab');
      await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
    }
    await queue.waitFor({state:'detached'});
    assert.ok(await sheet.evaluate(node=>node.contains(document.activeElement)&&document.activeElement.closest('.now-playing-scroll')),
      `${width}: focus lands on the revealed control, without closing the player`);
    await page.close();
  }
  if(screenshots) {
    const page=await browser.newPage({viewport:{width:1440,height:1000},reducedMotion:'reduce'});
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html`);
    await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
    await page.locator('.player-scene-cover img').waitFor();
    for(const [id,label] of scenes) {
      await selectScene(page,label);
      await page.screenshot({path:`${screenshots}/${id}-1440.png`});
    }
    await page.close();
  }
  assert.deepEqual(failures,[]);
  console.log('PASS: three scenes, long unbroken titles/credits/albums, 1440/960/390/320px, queue focus and landscape scroll, larger cover, raised list, consolidated roles');
} finally {await browser?.close();await server.close();}
