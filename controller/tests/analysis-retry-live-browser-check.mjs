import assert from 'node:assert/strict';
import {fileURLToPath} from 'node:url';
import {createServer} from 'vite';
import react from '@vitejs/plugin-react';

const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const target=new URL(process.env.MUSIC_GO_ANALYSIS_RETRY_ORIGIN);
assert.equal(target.hostname,'127.0.0.1');
const endpoint='/api/discovery/analysis-retries';
const server=await createServer({
  root:fileURLToPath(new URL('..',import.meta.url)),
  configFile:false,plugins:[react()],logLevel:'error',
  server:{host:'127.0.0.1',port:0,proxy:{'/api':target.origin}},
});
const owner=process.env.MUSIC_GO_ANALYSIS_RETRY_OWNER;
const reader=process.env.MUSIC_GO_ANALYSIS_RETRY_READER;
let browser;
const advance=async value=>{
  const response=await fetch(new URL(`/__test/phase?value=${value}`,target));
  assert.equal(response.status,200);
  return response.json();
};
const totals=async(phase,core_posts,engine_posts)=>{
  assert.deepEqual(await advance(phase),{core_posts,engine_posts});
};
const forbidden=[owner,reader,'synthetic-engine-private-detail','b0763817-2c06-4c65-ae85-19cbf1367c01'];
const commands=[];
const errors=[];
const brokenResponses=[];
const isRetry=response=>new URL(response.url()).pathname===endpoint;
const retryButton=page=>page.getByRole('button',{name:'실패한 분석 다시 실행'});
const refreshReceipt=page=>page.getByRole('button',{name:'분석 요청 상태 확인'});
const refreshEngine=page=>page.getByRole('button',{name:'분석 작업 상태 다시 확인'});
const receipt=page=>page.getByRole('region',{name:'분석 다시 실행'});

async function open(width,token=owner){
  const page=await browser.newPage({viewport:{width,height:800}});
  page.setDefaultTimeout(6500);
  page.on('pageerror',error=>errors.push(error.message));
  page.on('request',request=>{
    if(new URL(request.url()).pathname===endpoint&&request.method()==='POST')commands.push(request.postDataJSON());
  });
  page.on('response',async response=>{
    if(isRetry(response)){
      try{
        const raw=await response.text();
        if(forbidden.some(secret=>raw.includes(secret)))brokenResponses.push(response.status());
      }catch{}
    }
  });
  await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/tests/analysis-retry-preview.html?live=1`);
  await page.evaluate(token=>sessionStorage.setItem('test-analysis-retry-token',token),token);
  const status=page.waitForResponse(response=>new URL(response.url()).pathname==='/api/status');
  await page.getByRole('button',{name:'테스트 연결'}).click();
  const value=await (await status).json();
  assert.equal(value.admin,token===owner);
  assert.equal(value.capabilities.discovery_analysis_retry,token===owner);
  if(token===owner)await page.getByText('AudioMuse 작업 상태',{exact:true}).click();
  else{
    await page.getByTestId('core-role').getByText('reader').waitFor();
    assert.equal(await page.getByText('AudioMuse 작업 상태',{exact:true}).count(),0);
  }
  return page;
}
async function ready(page){
  await retryButton(page).waitFor();
  await page.waitForFunction(()=>!document.querySelector('.analysis-retry button:last-child')?.disabled);
}
async function awaitReceipt(page,label){
  await receipt(page).getByRole('status').filter({hasText:label}).waitFor();
}
async function readable(page){
  const text=await page.locator('main').innerText();
  assert.equal(forbidden.some(secret=>text.includes(secret)),false);
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
}
async function submit(page,code){
  const response=page.waitForResponse(response=>isRetry(response)&&response.request().method()==='POST');
  await retryButton(page).click();
  assert.equal((await response).status(),code);
}
async function read(page){
  await refreshReceipt(page).click();
}

try{
  await server.listen();
  browser=await chromium.launch({headless:true});
  const readerPage=await open(1100,reader);
  await readerPage.close();

  await totals(1,0,0);
  const accepted=await open(360);
  await ready(accepted);
  await totals(1,0,0);
  await submit(accepted,202);
  await awaitReceipt(accepted,'다시 요청한 분석 완료');
  assert.equal(await retryButton(accepted).isDisabled(),true);
  await read(accepted);
  await totals(1,1,1);
  await readable(accepted);
  await accepted.close();

  await advance(7);
  const notSubmitted=await open(1100);
  await ready(notSubmitted);
  await totals(2,1,1);
  await submit(notSubmitted,503);
  const error=receipt(notSubmitted).getByRole('alert').filter({hasText:'분석 요청 결과를 확인하지 못했습니다'});
  await error.waitFor();
  await read(notSubmitted);
  await error.waitFor();
  await awaitReceipt(notSubmitted,'다시 요청한 분석 완료'); // Only the earlier receipt exists.
  await totals(2,2,1);
  await readable(notSubmitted);
  await notSubmitted.close();

  await advance(3);
  const rejected=await open(1100);
  await ready(rejected);
  await submit(rejected,202);
  await awaitReceipt(rejected,'분석 요청이 접수되지 않음');
  await ready(rejected);
  await totals(4,3,2);
  await submit(rejected,202);
  await awaitReceipt(rejected,'다시 요청한 분석 완료');
  assert.equal(commands[2].failure_version,commands[3].failure_version);
  assert.notEqual(commands[2].command_id,commands[3].command_id);
  await totals(4,4,3);
  await readable(rejected);
  await rejected.close();

  await advance(5);
  const lost=await open(360);
  await ready(lost);
  await lost.route(`**${endpoint}`,async route=>{
    if(route.request().method()!=='POST')return route.continue();
    const result=await route.fetch({maxRetries:0});
    assert.equal(result.status(),202);
    assert.equal((await result.json()).receipt.state,'unconfirmed');
    await route.abort();
  });
  await retryButton(lost).click();
  await awaitReceipt(lost,'분석 요청 접수 여부 미확인');
  assert.equal(await retryButton(lost).isDisabled(),true);
  await read(lost);
  await totals(5,5,4);
  await readable(lost);
  await lost.close();

  const recovered=await open(360); // New browser context with only the test credential.
  await awaitReceipt(recovered,'분석 요청 접수 여부 미확인');
  await retryButton(recovered).waitFor();
  assert.equal(await retryButton(recovered).isDisabled(),true);
  await read(recovered);
  await totals(5,5,4);

  await advance(6);
  await refreshEngine(recovered).click();
  await ready(recovered);
  await awaitReceipt(recovered,'분석 요청 접수 여부 미확인');
  await totals(6,5,4);
  await submit(recovered,202);
  await awaitReceipt(recovered,'다시 요청한 분석 완료');
  assert.notEqual(commands[4].failure_version,commands[5].failure_version);
  assert.equal(commands.length,6);
  await totals(6,6,5);
  await readable(recovered);
  await recovered.close();
  assert.deepEqual(errors,[]);
  assert.deepEqual(brokenResponses,[]);
  console.log('PASS live Go/PostgreSQL analysis retry in Chromium, 6 POSTs to Core and 5 to the engine');
}finally{
  await browser?.close();
  await server.close();
}
