import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const target=new URL(process.env.MUSIC_GO_NAVIGATION_ORIGIN);
assert.equal(target.hostname,'127.0.0.1');
const token=process.env.MUSIC_GO_NAVIGATION_TOKEN;
const fixture=JSON.parse(process.env.MUSIC_GO_NAVIGATION_FIXTURE);
const sessionPath=`/api/playback/sessions/${fixture.session}`;
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),configFile:false,plugins:[react()],logLevel:'error',
  define:{__MUSIC_CORE_VERSION__:JSON.stringify('synthetic')},
  server:{host:'127.0.0.1',port:0,proxy:{'/api':target.origin}},
});
const queue=async()=>{
  const result=await fetch(target.origin+sessionPath,{headers:{Authorization:`Bearer ${token}`},cache:'no-store'});
  assert.equal(result.status,200);
  return (await result.json()).queue;
};
const apiResponse=(page,path,predicate=()=>true)=>page.waitForResponse(response=>{
  const request=response.request();
  return new URL(response.url()).pathname===path&&request.method()==='POST'&&predicate(request.postDataJSON());
});
const pairs=entries=>entries.map(({id,asset_id})=>[id,asset_id]);
const open=async(page,remember=false)=>{
  await page.addInitScript(({token,session,remember})=>{
    sessionStorage.setItem('core-token',token);
    if(remember)localStorage.setItem('music-core.last-session:'+JSON.stringify([location.origin,'owner']),session);
  },{token,session:fixture.session,remember});
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/`);
  await page.locator('.shell').waitFor();
};
async function checkHome(browser){
  const page=await browser.newPage({viewport:{width:360,height:780}});
  page.setDefaultTimeout(6500);
  try{
    const before=pairs(await queue());
    assert.deepEqual(before,fixture.entries.map((id,index)=>[id,fixture.assets[index]]));
    const catalog=(limit)=>apiResponse(page,'/api/catalog/query',body=>body.rule&&limit(body.limit));
    const more=page.locator('.home-taste-actions').getByRole('button',{name:'모두 보기'});
    const inspect=async(reply,expected)=>{
      const response=await reply;
      assert.equal(response.status(),200);
      const result=await response.json();
      assert.equal(result.total,expected.length);
      assert.deepEqual(result.items.map(item=>item.id).sort(),[...expected].sort());
      return response.request().postDataJSON().rule;
    };
    const first=catalog(limit=>limit===6);
    await open(page,true);
    const firstRule=await inspect(first,[fixture.firstPlay]);
    await page.getByRole('button',{name:'Synthetic Shelf 04 first 재생'}).waitFor();
    const firstMore=catalog(limit=>limit>6);
    await more.click();
    assert.deepEqual(await inspect(firstMore,[fixture.firstPlay]),firstRule);
    await page.goBack();

    const rediscover=apiResponse(page,'/api/catalog/query',body=>body.limit===6&&body.sort_by==='total_play_count');
    await page.getByRole('tab',{name:'다시 듣기'}).click();
    const rediscoverRule=await inspect(rediscover,fixture.rediscover);
    await page.getByRole('button',{name:'Synthetic Shelf 06 first 재생'}).waitFor();
    await page.getByRole('button',{name:'Synthetic Shelf 07 first 재생'}).waitFor();
    const rediscoverMore=catalog(limit=>limit>6);
    await more.click();
    assert.deepEqual(await inspect(rediscoverMore,fixture.rediscover),rediscoverRule);
    await page.goBack();

    await page.getByRole('button',{name:/이 곡과 비슷한 음악/}).click();
    await page.getByText('선택한 곡: Synthetic Shelf 01 first',{exact:true}).waitFor();
    const preview=apiResponse(page,'/api/discovery/preview');
    await page.getByRole('button',{name:'곡 미리 고르기'}).click();
    const discovery=await preview;
    assert.equal(discovery.request().postDataJSON().recipe.sources[0].seed_asset_id,fixture.assets[0]);
    assert.equal(discovery.status(),200);
    await page.goBack();
    assert.deepEqual(pairs(await queue()),before);
    const resume=page.getByRole('region',{name:'마지막 재생 이어 듣기'});
    const claim=apiResponse(page,sessionPath+'/output/claim');
    const play=apiResponse(page,sessionPath+'/commands',body=>body.action==='play');
    await resume.getByRole('button',{name:'이어서 재생'}).click();
    assert.equal((await claim).status(),200);
    assert.equal((await play).status(),200);
    await resume.waitFor({state:'hidden'});
    assert.deepEqual(pairs(await queue()),before);
    console.log('PASS real Core mobile home rules, both more routes, same-asset discovery preview, and resumed persisted queue after Core process restart');
  }finally{await page.close();}
}
let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  await checkHome(browser);
  for(const width of [360,1100]){
    const page=await browser.newPage({viewport:{width,height:780}});
    page.setDefaultTimeout(6500);
    const errors=[];
    page.on('pageerror',error=>errors.push(error.message));
    await open(page);
    await page.keyboard.press('Control+k');
    const unified=page.getByRole('searchbox',{name:'곡, 앨범, 아티스트 검색'});
    await unified.fill('Synthetic Shelf');
    await page.getByText('검색이 끝났습니다.',{exact:true}).waitFor();
    const more=page.getByRole('button',{name:'앨범 검색 결과 더 보기'});
    await more.click();
    const albumQuery=page.getByRole('textbox',{name:'앨범 검색',exact:true});
    const sort=page.getByRole('combobox',{name:'앨범 정렬'});
    const filterAdd=page.getByRole('combobox',{name:'필터 추가'});
    const controls=page.getByRole('button',{name:/필터·페이지/});
    const year=page.getByRole('combobox',{name:'발매 연도 필터'});
    await albumQuery.waitFor();
    assert.equal(await albumQuery.inputValue(),'Synthetic Shelf');
    await sort.selectOption('title');
    if(!await filterAdd.isVisible())await controls.click();
    await filterAdd.selectOption('year');
    await year.selectOption('2025');
    await page.getByText('50개 앨범',{exact:true}).waitFor();
    const heading='Synthetic Shelf 38';
    const card=page.locator('.album-card').filter({hasText:heading});
    await card.scrollIntoViewIfNeeded();
    await card.evaluate(element=>element.addEventListener('click',()=>{window.navigationScroll=scrollY;},{capture:true,once:true}));
    await card.click();
    const offset=await page.evaluate(()=>window.navigationScroll);
    assert.ok(offset>100,'fixture has real scrollable matching results');
    await page.locator('.page-heading h1').filter({hasText:heading}).waitFor();
    const next=page.getByRole('button',{name:'다음 곡에 추가',exact:true});
    const before=await queue();
    assert.deepEqual(before.filter(entry=>fixture.entries.includes(entry.id)).map(entry=>[entry.id,entry.asset_id]),
      fixture.entries.map((id,index)=>[id,fixture.assets[index]]));
    const reply=page.waitForResponse(response=>new URL(response.url()).pathname===sessionPath+'/commands'&&response.request().method()==='POST');
    await next.click();
    const command=await reply;
    assert.equal(command.status(),200);
    const body=command.request().postDataJSON();
    assert.equal(body.action,'insert_next');
    assert.deepEqual(body.source,{catalog:{kind:'album',album_id:fixture.album}});
    await page.getByText('현재 곡 다음에 앨범을 추가했습니다.',{exact:true}).waitFor();

    const after=await queue();
    assert.equal(after.length,before.length+2);
    assert.deepEqual(after.slice(1,3).map(entry=>entry.asset_id),fixture.targetAssets);
    assert.equal(new Set(after.map(entry=>entry.id)).size,after.length);
    assert.deepEqual([after[0],...after.slice(3)].map(({id,asset_id})=>[id,asset_id]),before.map(({id,asset_id})=>[id,asset_id]));
    await page.goBack();
    await albumQuery.waitFor();
    await page.getByText('50개 앨범',{exact:true}).waitFor();
    assert.equal(await albumQuery.inputValue(),'Synthetic Shelf');
    assert.equal(await sort.inputValue(),'title');
    await page.waitForFunction(expected=>Math.abs(scrollY-expected)<3,offset);
    if(!await filterAdd.isVisible())await controls.click();
    assert.equal(await year.inputValue(),'2025');
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);

    await page.goBack();
    await unified.waitFor();
    assert.equal(await unified.inputValue(),'Synthetic Shelf');
    if(width===1100){
      await unified.fill('Synthetic Shelf 04 first');
      await page.getByText('검색이 끝났습니다.',{exact:true}).waitFor();
      const result=page.getByRole('region',{name:'곡 검색 결과',exact:true}).locator('button[data-search-result]').filter({hasText:'Synthetic Shelf 04 first'});
      await result.waitFor();
      await unified.press('ArrowDown');
      assert.equal(await result.evaluate(element=>document.activeElement===element),true);
      const replace=apiResponse(page,sessionPath+'/commands',body=>body.action==='replace');
      await page.keyboard.press('Enter');
      const response=await replace;
      assert.equal(response.status(),200);
      assert.deepEqual(response.request().postDataJSON().source,{asset_ids:[fixture.firstPlay]});
      assert.deepEqual((await queue()).map(entry=>entry.asset_id),[fixture.firstPlay]);
      console.log('PASS desktop search ArrowDown and Enter issued real replace with the selected track');
    }
    assert.deepEqual(errors,[]);
    await page.close();
  }
  console.log('PASS real Go album search/filter/sort/scroll and detail insert_next with duplicate queue occurrences at 360px and 1100px');
}finally{await browser?.close();await server.close();}
