import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const target=new URL(process.env.MUSIC_GO_AUTODJ_BROWSER_ORIGIN);
assert.equal(target.hostname,'127.0.0.1');
const fixture=JSON.parse(process.env.MUSIC_GO_AUTODJ_BROWSER_FIXTURE);
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),
  configFile:false,plugins:[react()],logLevel:'error',
  server:{host:'127.0.0.1',port:0,proxy:{'/api':target.origin}},
});
const catalogPath='/api/catalog/query';
const title='Repeated suggestion';
const privateFields=[...Object.values(fixture.tokens),'credential_digest','recording_id','private-candidate','lease_digest'];
const cases=[
  {role:'owner',session:fixture.history_id,status:200,entries:true},
  {role:'owner',session:fixture.stale_id,status:200,entries:false},
  {role:'limited',session:fixture.history_id,status:200,entries:false},
  {role:'foreign',session:fixture.history_id,status:404},
  {role:'revoked',session:fixture.history_id,status:401},
];

let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  const page=await browser.newPage({viewport:{width:390,height:800}});
  page.setDefaultTimeout(5000);
  const requests=[];
  const errors=[];
  page.on('pageerror',error=>errors.push(error.message));
  page.on('request',req=>{
    const path=new URL(req.url()).pathname;
    if(path.startsWith('/api/'))requests.push({path,method:req.method(),body:req.postDataJSON()});
  });
  const responseAt=path=>page.waitForResponse(response=>new URL(response.url()).pathname===path);
  for(const {role,session,status,entries} of cases){
    const url=new URL(`http://127.0.0.1:${server.httpServer.address().port}/tests/recommendation-history-preview.html`);
    url.searchParams.set('live','1');
    url.searchParams.set('session',session);
    const start=requests.length;
    await page.goto(url.href);
    await page.evaluate(token=>sessionStorage.setItem('test-recommendation-history-token',token),fixture.tokens[role]);
    const summary=page.getByText('추천으로 추가된 곡',{exact:true});
    await summary.waitFor();
    await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
    assert.equal(requests.length,start,'collapsed recommendation history made an API request');

    const path=`/api/playback/sessions/${session}/autodj/history`;
    const historyReply=responseAt(path);
    const catalogReply=entries?responseAt(catalogPath):undefined;
    void catalogReply?.catch(()=>{});
    await summary.click();
    const history=await historyReply;
    assert.equal(history.status(),status,role);
    assert.equal(history.headers()['cache-control'],'no-store');
    const raw=await history.text();
    assert.equal(privateFields.some(field=>raw.includes(field)),false);
    if(entries){
      const result=JSON.parse(raw);
      assert.equal(result.history_limit,100);
      assert.equal(result.repeat_exclusion_limit,1000);
      assert.deepEqual(result.entries.map(entry=>entry.entry_id),fixture.entry_ids);
      assert.deepEqual(result.entries.map(entry=>entry.asset_id),[fixture.asset_id,fixture.asset_id]);
      assert.deepEqual(result.entries.map(entry=>entry.method),['library','sonic']);

      const catalog=await catalogReply;
      assert.equal(catalog.status(),200);
      assert.equal(catalog.headers()['x-music-core-catalog'],'go-postgresql');
      const results=await catalog.json();
      assert.deepEqual(results.items.map(track=>track.id),[fixture.asset_id]);

      const rows=page.getByRole('list',{name:'추천 추가 내역'}).getByRole('listitem');
      await rows.nth(1).waitFor();
      assert.equal(await rows.count(),2);
      assert.equal(await page.getByText(title,{exact:true}).count(),2);
      await rows.nth(0).getByText('라이브러리에서 선택',{exact:true}).waitFor();
      await rows.nth(1).getByText('음향 분석',{exact:true}).waitFor();
      assert.deepEqual(requests.slice(start),[
        {path,method:'GET',body:null},
        {path:catalogPath,method:'POST',body:{asset_ids:[fixture.asset_id],limit:100,include_unavailable:false}},
      ]);
    }else{
      if(status===200){
        assert.deepEqual(JSON.parse(raw).entries,[]);
        await page.getByRole('status').filter({hasText:'기록된 추천 추가 내역이 없습니다.'}).waitFor();
      }else{
        await page.getByRole('alert').filter({hasText:'연결과 접근 권한을 확인해 주세요'}).waitFor();
      }
      assert.equal(await page.getByText(title,{exact:true}).count(),0);
      assert.deepEqual(requests.slice(start),[{path,method:'GET',body:null}]);
    }
    const visible=await page.locator('main').innerText();
    assert.equal(privateFields.some(field=>visible.includes(field)),false);
  }
  assert.deepEqual(errors,[]);
  await page.close();
  console.log('PASS real Go history and catalog, committed duplicate occurrences, stale refill, and revoked access');
}finally{
  await browser?.close();
  await server.close();
}
