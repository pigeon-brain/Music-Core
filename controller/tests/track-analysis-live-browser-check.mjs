import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const target=new URL(process.env.MUSIC_GO_TRACK_ANALYSIS_ORIGIN);
assert.equal(target.hostname,'127.0.0.1');
const endpoint='/api/discovery/track-analysis';
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),
  configFile:false,plugins:[react()],logLevel:'error',
  server:{host:'127.0.0.1',port:0,proxy:{[endpoint]:target.origin}},
});
const identity=number=>`f0000000-0000-4000-8000-${String(number).padStart(12,'0')}`;
const cases=[
  [1,'reader',200,'analysis_data_present','분석 데이터 확인됨','현재 원본 파일과 일치하는 분석인지'],
  [2,'reader',200,'unconfirmed','분석 데이터 미확인','분석 실패나 대기 상태로 단정할 수 없습니다'],
  [4,'reader',200,'unavailable','분석 데이터 조회 불가','분석 엔진의 응답을 확인하지 못했습니다'],
  [5,'reader',200,'unconfirmed','분석 데이터 미확인','조회 중 곡 정보가 변경됐습니다'],
  [3,'owner',200,'analysis_data_present','분석 데이터 확인됨','현재 원본 파일과 일치하는 분석인지'],
  [3,'reader',404,null,null,null],
  [1,'unsigned',401,null,null,null],
];
const secrets=[process.env.MUSIC_GO_TRACK_ANALYSIS_READER,process.env.MUSIC_GO_TRACK_ANALYSIS_OWNER,
  'synthetic-provider-private','synthetic-core','embedding','content_hash'];

let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  for(const width of [360,1100]){
    const page=await browser.newPage({viewport:{width,height:800}});
    page.setDefaultTimeout(5000);
    const errors=[];
    const calls=[];
    page.on('pageerror',error=>errors.push(error.message));
    page.on('request',request=>{if(new URL(request.url()).pathname===endpoint)calls.push(request.postDataJSON());});
    const responseForTrack=()=>page.waitForResponse(response=>new URL(response.url()).pathname===endpoint);
    for(const [number,role,status,state,label,explanation] of cases){
      const asset=identity(number);
      const url=new URL(`http://127.0.0.1:${server.httpServer.address().port}/tests/track-analysis-preview.html`);
      url.searchParams.set('live','1');
      url.searchParams.set('asset',asset);
      const token=process.env[`MUSIC_GO_TRACK_ANALYSIS_${role.toUpperCase()}`]||'';
      await page.goto(url.href);
      await page.evaluate(token=>sessionStorage.setItem('test-track-analysis-token',token),token);
      const summary=page.getByText('이 곡의 분석 상태',{exact:true});
      await summary.waitFor();
      const before=calls.length;
      await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
      assert.equal(calls.length,before,'opening the track view fetched analysis eagerly');
      const received=responseForTrack();
      await summary.click();
      const response=await received;
      assert.equal(response.status(),status,`unexpected Core response for case ${number}, ${role}`);
      assert.equal(response.headers()['cache-control'],'no-store');
      assert.deepEqual(calls.slice(before),[{asset_ids:[asset]}]);
      const raw=await response.text();
      assert.equal(secrets.some(secret=>raw.includes(secret)),false);
      if(status===200){
        const evidence=JSON.parse(raw);
        assert.equal(evidence.scope,'tracks');
        assert.equal(evidence.tracks.length,1);
        assert.equal(evidence.tracks[0].asset_id,asset);
        assert.equal(evidence.tracks[0].state,state);
        assert.equal(evidence.tracks[0].revision_verified,false);
        if(number===5)assert.equal(evidence.tracks[0].reason,'file_changed');
        await page.getByRole('status').filter({hasText:label}).waitFor();
        await page.getByText(explanation,{exact:false}).waitFor();
      }else{
        await page.getByRole('alert').filter({hasText:'연결과 접근 권한을 확인해 주세요'}).waitFor();
      }
      if(number===1&&role==='reader'){
        const refreshed=responseForTrack();
        await page.getByRole('button',{name:'분석 데이터 다시 확인'}).click();
        assert.equal((await refreshed).status(),200);
        await page.getByRole('status').filter({hasText:label}).waitFor();
        assert.deepEqual(calls.slice(before),[{asset_ids:[asset]},{asset_ids:[asset]}]);
      }
      const text=await page.locator('main').innerText();
      assert.equal(secrets.some(secret=>text.includes(secret)),false);
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
    }
    assert.deepEqual(errors,[]);
    await page.close();
  }
  console.log('PASS real Go/PostgreSQL track analysis in Chromium, 360px and 1100px');
}finally{
  await browser?.close();
  await server.close();
}
