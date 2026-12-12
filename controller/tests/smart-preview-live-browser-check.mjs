import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const target=new URL(process.env.MUSIC_GO_NAVIGATION_ORIGIN);
assert.equal(target.hostname,'127.0.0.1');
const token=process.env.MUSIC_GO_NAVIGATION_TOKEN;
const catalogPath='/api/catalog/query';
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),configFile:false,plugins:[react()],logLevel:'error',
  define:{__MUSIC_CORE_VERSION__:JSON.stringify('synthetic')},
  server:{host:'127.0.0.1',port:0,proxy:{'/api':target.origin}},
});

async function staged(page,{field,total,count,bytes,unknown,selected,display},change){
  const response=page.waitForResponse(result=>{
    const request=result.request();
    if(new URL(request.url()).pathname!==catalogPath||request.method()!=='POST')return false;
    const body=request.postDataJSON();
    return body.selection_limit===count&&body.rule?.children?.[0]?.field===field;
  });
  await change();
  const result=await response;
  assert.equal(result.status(),200);
  const request=result.request().postDataJSON();
  assert.equal(request.include_unavailable,false);
  assert.equal(request.offset,0);
  assert.equal(request.query,'');
  const payload=await result.json();
  assert.equal(payload.total,total);
  assert.deepEqual(payload.selection_storage,{selected_count:count,known_bytes:bytes,unknown_count:unknown});
  assert.deepEqual(payload.items.map(track=>track.metadata.title),selected);
  await page.getByText(`조건 일치 ${total}곡 · 현재 정렬에서 최대 ${count}곡을 저장합니다.`,{exact:true}).waitFor();
  await page.getByRole('status').filter({hasText:display}).waitFor();
}

let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  for(const width of [360,1100]){
    const page=await browser.newPage({viewport:{width,height:820}});
    page.setDefaultTimeout(7000);
    const errors=[],writes=[];
    page.on('pageerror',error=>errors.push(error.message));
    page.on('request',request=>{
      const path=new URL(request.url()).pathname;
      if(/^\/api\/playlists(?:\/|$)/.test(path)&&request.method()!=='GET')writes.push(request.method());
    });
    await page.addInitScript(value=>sessionStorage.setItem('core-token',value),token);
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
    const playlistNav=page.locator('button[title="나의 재생목록"]');
    await playlistNav.waitFor({state:'attached'});
    await playlistNav.evaluate(button=>button.click());
    await page.getByRole('button',{name:'스마트 목록 만들기'}).click();

    const cap=page.getByLabel('최대 곡 수',{exact:true});
    const starter=async name=>{
      await page.getByText('예시 조건으로 시작',{exact:true}).click();
      await page.getByRole('button',{name}).click();
    };
    await cap.fill('3');
    await staged(page,{field:'added_at',total:3,count:3,bytes:'4194304',unknown:1,
      selected:['A Recent Known','B Recent Unknown','C Recent Known'],
      display:'선택한 3곡 · 크기가 확인된 원본 약 4 MiB · 1곡 크기 미확인'},
    ()=>starter(/최근 추가한 미청취 곡/));

    await staged(page,{field:'added_at',total:3,count:1,bytes:'1048576',unknown:0,
      selected:['A Recent Known'],display:'선택한 1곡 · 원본 합계 약 1 MiB'},()=>cap.fill('1'));

    await cap.fill('2');
    await staged(page,{field:'favorite',total:2,count:2,bytes:'9437184',unknown:0,
      selected:['A Recent Known','E Old Favorite'],display:'선택한 2곡 · 원본 합계 약 9 MiB'},
    ()=>starter(/오래 듣지 않은 좋아요/));

    await cap.fill('0');
    assert.equal(await page.getByRole('button',{name:'목록 저장',exact:true}).isDisabled(),true);
    assert.deepEqual(writes,[]);
    assert.deepEqual(errors,[]);
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
    await page.close();
  }
  console.log('PASS standalone Go/PostgreSQL smart preview counts, known and unknown bytes, cap/rule changes before save, 360px and 1100px');
}finally{
  await browser?.close();
  await server.close();
}
