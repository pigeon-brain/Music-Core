import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),
  server:{host:'127.0.0.1',port:0},logLevel:'error',
});
const condition=(field,op,value)=>({kind:'condition',field,op,...(value===undefined?{}:{value})});
const examples=[
  {name:'최근 추가한 미청취 곡',limit:37,rule:{kind:'all',children:[
    condition('added_at','newer_than_days',30),condition('total_play_count','eq',0),
  ]}},
  {name:'오래 듣지 않은 좋아요',limit:71,rule:{kind:'all',children:[
    condition('favorite','eq',true),{kind:'any',children:[
      condition('total_last_played','older_than_days',90),condition('total_last_played','missing'),
    ]},
  ]}},
];
let browser;
try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  const base=`http://127.0.0.1:${server.httpServer.address().port}/tests/offline-smart-starters-preview.html`;
  for(const width of [360,1100]){
    const page=await browser.newPage({viewport:{width,height:850}});
    const errors=[],apiPaths=[];
    page.on('pageerror',error=>errors.push(error.message));
    page.on('request',request=>{
      const path=new URL(request.url()).pathname;
      if(path.startsWith('/api/'))apiPaths.push(path);
    });
    const state=()=>page.evaluate(()=>window.offlineStarterFixture);
    const starters=page.getByText('예시 조건으로 시작',{exact:true});
    const limit=page.getByRole('spinbutton',{name:'스마트 목록 최대 곡 수'});
    const name=page.getByRole('textbox',{name:'오프라인 목록 이름'});
    const save=page.getByRole('button',{name:'기기에 저장',exact:true});
    const overflow=async()=>assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    for(const example of examples){
      await page.goto(base);
      await starters.waitFor();
      await page.getByText('오프라인에서는 결과 미리보기를 제공하지 않습니다.',{exact:false}).waitFor();
      await limit.fill(String(example.limit));
      await page.getByRole('combobox',{name:'스마트 목록 정렬'}).selectOption('artist');
      await starters.click();
      await overflow();
      await page.getByRole('button',{name:new RegExp(example.name)}).click();
      assert.equal(await limit.inputValue(),String(example.limit));
      assert.equal(await name.inputValue(),example.name);
      assert.equal(await page.getByRole('combobox',{name:'스마트 목록 정렬'}).inputValue(),'title');
      assert.deepEqual((await state()).calls,[]);
      await save.click();
      await page.getByRole('status').filter({hasText:'기기에 저장했습니다'}).waitFor();
      const draft={name:example.name,kind:'SMART',entries:[],rule:example.rule,sort_by:'title',limit:example.limit};
      const stored=await state();
      assert.deepEqual(stored.calls,[{action:'playlist-create',draft}]);
      assert.deepEqual(stored.created,[draft]);
      assert.equal(await starters.count(),0);
      await overflow();
    }

    await page.goto(base+'?mode=existing');
    await page.getByRole('heading',{name:'스마트 재생목록 편집'}).waitFor();
    assert.equal(await starters.count(),0);
    assert.equal(await name.inputValue(),'기존 기기 목록');
    assert.equal(await limit.inputValue(),'23');
    assert.equal(await page.getByRole('combobox',{name:'스마트 목록 정렬'}).inputValue(),'artist');
    assert.equal(await save.isDisabled(),true);
    assert.equal(await page.getByText(/전체 카탈로그|일치하는 곡 수|예상 결과/).count(),0);
    const before=await state();
    await page.getByRole('button',{name:'기기 상태 다시 읽기'}).click();
    await page.waitForFunction(()=>window.offlineStarterFixture.calls.length===2);
    assert.deepEqual(await state(),{...before,calls:[{action:'playlist-open',plan_id:'existing-plan'},{action:'playlist-open',plan_id:'existing-plan'}]});
    await overflow();

    await page.goto(base+'?mode=static');
    await page.getByRole('heading',{name:'새 일반 재생목록'}).waitFor();
    assert.equal(await starters.count(),0);
    await overflow();
    assert.deepEqual(apiPaths,[]);
    assert.deepEqual(errors,[]);
    await page.close();
  }
  console.log('PASS offline SMART starter drafts, existing plan, offline preview boundary, and 360/1100 layout');
}finally{
  await browser?.close();
  await server.close();
}
