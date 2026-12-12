import assert from 'node:assert/strict';
import {createRequire} from 'node:module';
import {createServer} from 'vite';

const require=createRequire(import.meta.url);
const {chromium}=require(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({server:{host:'127.0.0.1',port:0},logLevel:'error'});
let browser;
try {
  await server.listen();
  browser=await chromium.launch({headless:true});
  for(const size of [1000,20000]){
    const page=await browser.newPage({viewport:{width:size===1000?360:780,height:size===1000?800:360},reducedMotion:'reduce'});
    const errors=[];
    page.on('pageerror',error=>errors.push(error.message));
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/now-playing-preview.html?queue-size=${size}`);
    if(size===20000){
      await page.getByRole('button',{name:'재생 화면 열기',exact:true}).click();
      await page.getByRole('button',{name:'가사·정보형',exact:true}).click();
    }
    const open=page.getByRole('button',{name:'재생목록',exact:true});
    await open.focus();
    await page.keyboard.press('Enter');
    const panel=page.locator('.queue-panel'),rows=panel.locator('.queue-entries>li');
    await rows.nth(99).waitFor();
    assert.equal(await rows.count(),100);
    const firstGrip=rows.first().locator('.queue-grip');
    const beforeCancel=await rows.evaluateAll(items=>items.map(row=>row.dataset.entryId));
    await firstGrip.focus();
    await page.keyboard.press('Space');
    await panel.locator('.queue-sortable[data-dragging="true"]').waitFor();
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Escape');
    await panel.locator('.queue-sortable[data-dragging="false"]').waitFor();
    assert.ok(await firstGrip.evaluate(node=>node===document.activeElement), 'Escape returns focus to the queue grip');
    assert.deepEqual(await rows.evaluateAll(items=>items.map(row=>row.dataset.entryId)),beforeCancel);
    assert.equal(await page.evaluate(()=>window.lastCommand?.action),undefined);
    const toggle=panel.getByRole('button',{name:'재생목록 검색',exact:true});
    await toggle.click();
    const input=panel.getByRole('searchbox',{name:'재생목록 검색어'});
    await page.waitForFunction(()=>document.activeElement?.getAttribute('aria-label')==='재생목록 검색어');
    await input.fill('공통 앨범');
    await panel.getByText(`검색 결과 ${size.toLocaleString()}곡`,{exact:true}).waitFor();
    await panel.getByRole('button',{name:'다음 재생목록 페이지',exact:true}).click();
    await panel.getByRole('button',{name:'101번 큐 항목 재생',exact:true}).waitFor();
    assert.equal(await rows.count(),100);

    await input.fill('song 日本 artist');
    await panel.getByText('검색 결과 2곡',{exact:true}).waitFor();
    assert.deepEqual(await rows.evaluateAll(items=>items.map(row=>row.dataset.entryId)),['occurrence-2',`occurrence-${size}`]);
    assert.equal(await panel.locator('.queue-grip:enabled').count(),0);
    assert.equal(await panel.getByRole('button',{name:'재생목록 비우기',exact:true}).isDisabled(),true);
    await panel.getByRole('button',{name:`${size}번 큐 항목 재생`,exact:true}).click();
    await page.waitForFunction(id=>window.lastCommand?.action==='select'&&window.lastCommand.entry_id===id,`occurrence-${size}`);
    const remove=panel.getByRole('button',{name:'2번 큐 항목 제거',exact:true});
    if(size===20000){
      await remove.and(panel.locator('button:enabled')).hover();
      assert.ok(await remove.evaluate(node=>{
        const {color,backgroundColor}=getComputedStyle(node);
        return Math.min(...color.match(/\d+/g).slice(0,3).map(Number))>175 &&
          Math.max(...backgroundColor.match(/\d+/g).slice(0,3).map(Number))<100;
      }), 'the dark removal icon stays visible on hover');
    }
    await remove.click();
    await page.waitForFunction(()=>window.lastCommand?.action==='remove'&&window.lastCommand.entry_id==='occurrence-2');
    await panel.getByText('검색 결과 1곡',{exact:true}).waitFor();
    assert.deepEqual(await rows.evaluateAll(items=>items.map(row=>row.dataset.entryId)),[`occurrence-${size}`]);
    await input.fill('검색에 없는 이름');
    await panel.getByText('일치하는 곡이 없습니다.',{exact:true}).waitFor();
    assert.equal(await rows.count(),0);

    await input.press('Escape');
    await input.waitFor({state:'hidden'});
    assert.ok(await toggle.evaluate(node=>node===document.activeElement));
    await rows.nth(99).waitFor();
    assert.equal(await rows.count(),100);
    await toggle.press('Escape');
    await panel.waitFor({state:'detached'});
    assert.ok(await open.evaluate(node=>node===document.activeElement));
    assert.deepEqual(errors,[]);
    await page.close();
  }
  console.log('PASS: 1,000 and 20,000 queue entries, filtering, pagination, duplicates, play, remove and keyboard focus');
} finally {await browser?.close();await server.close();}
