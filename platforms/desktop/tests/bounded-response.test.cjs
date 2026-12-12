const {test}=require('node:test'),assert=require('node:assert/strict');
const {MAX_CHARACTERS,MAX_BYTES,readBoundedText}=require('../bounded-response.cjs');
const subsonic=require('../subsonic-client.cjs');
function fixture(chunks,{headers={},status=200,failAt}={}){
 let index=0,cancelled=false;
 const stream=new ReadableStream({
  pull(controller){if(index===failAt){controller.error(Error('fixture read failure'));return;}if(index<chunks.length)controller.enqueue(chunks[index++]);else controller.close();},
  cancel(){cancelled=true;}
 },{highWaterMark:0});
 const response=new Response(stream,{headers,status});
 return {response,get cancelled(){return cancelled;},get reads(){return index;}};
}
test('split UTF8, BOM and exact character/byte limits preserve decoded text',async()=>{
 const expected='{"title":"음악 🎵"}',data=Buffer.concat([Buffer.from([0xef,0xbb,0xbf]),Buffer.from(expected)]);
 const f=fixture(Array.from(data,byte=>Uint8Array.of(byte)));
 assert.equal(await readBoundedText(f.response,{maxCharacters:expected.length,maxBytes:data.length}),expected);
 assert.equal(f.response.body.locked,false);assert.equal(f.cancelled,false);
 assert.equal(MAX_CHARACTERS,16*1024*1024);assert.equal(MAX_BYTES,3*MAX_CHARACTERS+3);
});
test('chunked and misreported small content length cannot bypass byte ceiling',async()=>{
 for(const headers of [{},{'content-length':'1'}]){
  const f=fixture([Buffer.from('1234'),Buffer.from('5678'),Buffer.from('unused')],{headers});
  await assert.rejects(readBoundedText(f.response,{maxCharacters:100,maxBytes:7}),/너무 큽니다/);
  assert.equal(f.cancelled,true);assert.equal(f.reads,2);assert.equal(f.response.body.locked,false);
 }
});
test('character ceiling applies incrementally even when byte limit allows more',async()=>{
 const f=fixture([Buffer.from('음악'),Buffer.from('가'),Buffer.from('unused')]);
 await assert.rejects(readBoundedText(f.response,{maxCharacters:2,maxBytes:100}),/너무 큽니다/);
 assert.equal(f.cancelled,true);assert.equal(f.reads,2);
});
test('large sequences of small chunks and incomplete final UTF8 preserve Fetch text semantics',async()=>{
 const chunks=Array.from({length:1025},()=>Buffer.from('가'.repeat(64)));
 chunks.push(Uint8Array.of(0xe2,0x82));
 const f=fixture(chunks);
 assert.equal(await readBoundedText(f.response),'가'.repeat(1025*64)+'\uFFFD');
 assert.equal(f.response.body.locked,false);
});
test('known oversized content length rejects and cancels without reading',async()=>{
 const f=fixture([Buffer.from('unused')],{headers:{'content-length':'100'}});
 await assert.rejects(readBoundedText(f.response,{maxCharacters:100,maxBytes:7}),/너무 큽니다/);
 assert.equal(f.cancelled,true);assert.equal(f.reads,0);assert.equal(f.response.body.locked,false);
});
test('interrupted stream preserves error and releases reader without partial success',async()=>{
 const f=fixture([Buffer.from('{"partial":')],{failAt:1});
 await assert.rejects(readBoundedText(f.response),/fixture read failure/);
 assert.equal(f.response.body.locked,false);
});
test('HTTP errors cancel the unread body and retain status message',async t=>{
 const f=fixture([Buffer.from('never-read')],{status:401});
 t.mock.method(global,'fetch',async()=>f.response);
 await assert.rejects(subsonic.jsonRequest({url:'https://fixture.invalid',username:'listener'},'fixture','ping'),/\(401\)/);
 assert.equal(f.cancelled,true);assert.equal(f.reads,0);
});
test('success and Subsonic auth errors retain JSON status and total contracts',async t=>{
 const mock=t.mock.method(global,'fetch',async()=>Response.json({'subsonic-response':{status:'ok',song:{title:'음악 🎵'}}},{headers:{'x-total-count':'7'}}));
 const args=[{url:'https://fixture.invalid',username:'listener'},'fixture','getSong',{id:'one'}];
 const result=await subsonic.jsonRequest(...args);assert.equal(result.data.song.title,'음악 🎵');assert.equal(result.total,7);
 for(const [code,status] of [[40,401],[41,401],[44,401],[50,403],[70,400]]){
  mock.mock.mockImplementation(async()=>Response.json({'subsonic-response':{status:'failed',error:{code,message:'denied'}}}));
  await assert.rejects(subsonic.jsonRequest(...args),error=>error.status===status&&error.message==='denied');
 }
 mock.mock.mockImplementation(async()=>new Response('invalid JSON'));
 await assert.rejects(subsonic.jsonRequest(...args),/올바르지 않습니다/);
});
