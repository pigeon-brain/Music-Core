import assert from 'node:assert/strict';
import {createServer} from 'vite';
import {fileURLToPath} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({root:fileURLToPath(new URL('..',import.meta.url)),logLevel:'error',server:{host:'127.0.0.1',port:0}});let browser;
try{
 await server.listen();browser=await chromium.launch({headless:true});
 for(const width of [360,1100]){
  const page=await browser.newPage({viewport:{width,height:900}});const errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/navigation-preview.html${width===360?'?selection-storage':''}`);
  await page.waitForFunction(()=>document.querySelector('button[title="나의 재생목록"]'));
  await page.evaluate(()=>document.querySelector('button[title="나의 재생목록"]').click());
  await page.getByRole('button',{name:'스마트 목록 만들기'}).click();await page.getByText('예시 조건으로 시작',{exact:true}).click();await page.getByRole('button',{name:/최근 추가한 미청취 곡/}).click();
  await page.getByLabel('최대 곡 수',{exact:true}).fill('3');await page.waitForFunction(()=>smartRequests.at(-1)?.limit===3&&smartRequests.at(-1)?.rule?.kind==='all',{},{timeout:5000});
  await page.getByText('조건 일치 130곡 · 현재 정렬에서 최대 3곡을 저장합니다.',{exact:true}).waitFor();
  assert.equal(await page.getByRole('textbox',{name:'음악 검색',exact:true}).count(),0);
  const request=await page.evaluate(()=>smartRequests.at(-1));assert.equal(request.selection_limit,width===360?3:undefined);
  if(width===360)await page.getByText(/선택한 3곡 · 크기가 확인된 원본 약 2 MiB · 1곡 크기 미확인/).waitFor();
  else await page.getByText('저장 용량을 확인할 수 없습니다.',{exact:true}).waitFor();
  assert.equal(request.query,'');assert.equal(request.include_unavailable,false);assert.equal(request.offset,0);assert.equal(request.rule.children[1].field,'total_play_count');
  await page.screenshot({path:`/tmp/musiccore-smart-preview-${width}.png`,fullPage:true});
  await page.getByLabel('최대 곡 수',{exact:true}).fill('0');assert.equal(await page.getByRole('button',{name:'목록 저장',exact:true}).isDisabled(),true);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);assert.deepEqual(errors,[]);await page.close();
 }
 console.log('PASS: actual app starter rule, cap3 despite page size, saved query scope, invalid cap guard at360/1100');
}finally{await browser?.close();await server.close();}
