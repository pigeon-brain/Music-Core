import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import ts from 'typescript';
const source = await readFile(new URL('../src/playback/NativeEndpoint.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } });
const { NativeEndpoint, nativeTransport } = await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);

test('native output retains playback when the UI closes and transfers bounded claims', async () => {
  const calls = [];
  const bridge = { onmessage: null, postMessage(message) {
    const call = JSON.parse(message); calls.push(call);
    this.onmessage({data: '{malformed'});
    this.onmessage({data: JSON.stringify({ id: 'stale', result: {} })});
    this.onmessage({data: JSON.stringify({id:call.id, result: call.action === 'hello' ? {clientId:'phone', sessionId:'session'} : {accepted:true}})});
  }};
  globalThis.window = { MusicCoreNativeBridge: bridge };
  const adapter = await NativeEndpoint.connect('');
  const state = {id:'session', output:{id:'phone',connected:true}, queue:Array.from({length:5000}, (_,i)=>({id:i, metadata:'x'.repeat(1024)}))};
  await adapter.acceptClaim({session:state, lease_token:'test-only', lease_seconds:15}, performance.now());
  assert.equal(adapter.owns(), true);
  assert.equal(calls[1].body.result.session.queue, undefined);
  assert.ok(JSON.stringify(calls[1]).length < 1000);
  adapter.dispose();
  assert.deepEqual(calls.map(c=>c.action), ['hello','claim']);
  adapter.update({...state, output:{id:'other',connected:true}});
  assert.equal(adapter.owns(), false);
});

test('a rejected native bridge request reports failure without an unhandled timeout', async () => {
  globalThis.window = {MusicCoreNativeBridge:{postMessage(){throw new Error('bridge closed');}, onmessage:null}};
  await assert.rejects(NativeEndpoint.connect(''), /bridge closed/);
});

test('native HTTP transport preserves arrays, method, body, authentication and conflict status', async () => {
  const bridge = {onmessage:null, postMessage(raw) {
    const call=JSON.parse(raw);
    assert.equal(call.action,'api'); assert.equal(call.body.path,'/playlists');
    assert.equal(call.body.token,'test-token'); assert.equal(call.body.method,'PUT');
    assert.deepEqual(call.body.body,{expected_version:3});
    this.onmessage({data:JSON.stringify({id:call.id,result:[{id:'playlist'}]})});
  }};
  globalThis.window={MusicCoreNativeBridge:bridge};
  const reply=await nativeTransport('/api/playlists',{method:'PUT',headers:{Authorization:'Bearer test-token'},body:'{"expected_version":3}'});
  assert.deepEqual(await reply.json(),[{id:'playlist'}]);
  bridge.postMessage=function(raw){this.onmessage({data:JSON.stringify({id:JSON.parse(raw).id,error:'충돌',status:409})});};
  const conflict=await nativeTransport('/api/playlists');
  assert.equal(conflict.status,409); assert.deepEqual(await conflict.json(),{detail:'충돌'});
  await assert.rejects(nativeTransport('https://external.example/api/playlists'),/잘못된/);
});

test('cancelled native queries ignore late responses and do not leak pending timers', async()=>{
  const posted=[];
  const bridge={onmessage:null,postMessage(raw){posted.push(JSON.parse(raw));}};
  globalThis.window={MusicCoreNativeBridge:bridge};
  const abort=new AbortController();
  const pending=nativeTransport('/api/catalog/query',{method:'POST',body:'{"query":"old"}',signal:abort.signal});
  abort.abort();
  await assert.rejects(pending,{name:'AbortError'});
  bridge.onmessage({data:JSON.stringify({id:posted[0].id,result:{items:['stale']}})});
  await assert.rejects(nativeTransport('/api/catalog/query',{signal:abort.signal}),{name:'AbortError'});
  assert.equal(posted.length,2);
  assert.equal(posted[1].action,'cancel-api');
  assert.equal(posted[1].body.request_id,posted[0].id);
});

test('UI cancellation never sends native cancellation for a playlist mutation', async()=>{
  const posted=[];
  globalThis.window={MusicCoreNativeBridge:{onmessage:null,postMessage(raw){posted.push(JSON.parse(raw));}}};
  const abort=new AbortController();
  const pending=nativeTransport('/api/playlists/p',{method:'PUT',body:'{"entries":["a"]}',signal:abort.signal});
  abort.abort();
  await assert.rejects(pending,{name:'AbortError'});
  assert.equal(posted.length,1);
});

test('M3U read operations cancel native HTTP, document cancellation carries the exact picker request ID',async()=>{
  const source=await readFile(new URL('../src/playback/NativeEndpoint.ts',import.meta.url),'utf8');
  const compiled=ts.transpileModule(source,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
  const {nativeRequest}=await import(`data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}`);
  for(const path of ['/playlist-files/preview','/playlists/abc/export-m3u']){
    const posted=[];globalThis.window={MusicCoreNativeBridge:{onmessage:null,postMessage(raw){posted.push(JSON.parse(raw));}}};
    const abort=new AbortController(),pending=nativeTransport('/api'+path,{method:'POST',body:'{}',signal:abort.signal});abort.abort();
    await assert.rejects(pending,{name:'AbortError'});assert.equal(posted[1].action,'cancel-api');assert.equal(posted[1].body.request_id,posted[0].id);
  }
  const posted=[];globalThis.window={MusicCoreNativeBridge:{onmessage:null,postMessage(raw){posted.push(JSON.parse(raw));}}};
  const abort=new AbortController(),pending=nativeRequest('document-save',{filename:'list.m3u8'},abort.signal);abort.abort();
  await assert.rejects(pending,{name:'AbortError'});assert.equal(posted[1].action,'cancel-document');assert.equal(posted[1].body.request_id,posted[0].id);
});
