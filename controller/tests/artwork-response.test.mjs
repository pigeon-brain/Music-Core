import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const built=await build({entryPoints:[fileURLToPath(new URL('../src/artworkResponse.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {readArtworkBlob}=await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].contents).toString('base64')}`);

test('accepted fragmented image is byte exact at the existing 8 MiB boundary',async()=>{
  const source=new Uint8Array(8*1024*1024);for(let i=0;i<source.length;i++)source[i]=i%251;
  let offset=0;
  const response=new Response(new ReadableStream({pull(controller){
    if(offset===source.length){controller.close();return;}
    const end=Math.min(source.length,offset+1137);controller.enqueue(source.subarray(offset,end));offset=end;
  }}),{headers:{'Content-Type':'image/png'}});
  const blob=await readArtworkBlob(response);
  assert.equal(blob.type,'image/png');assert.deepEqual(new Uint8Array(await blob.arrayBuffer()),source);
  assert.equal(response.body.locked,false);
});

for(const declared of [null,'1'])test(`oversized stream stops at the limit with ${declared===null?'missing':'false'} length`,async()=>{
  let sent=0,cancelled=false;
  const chunk=new Uint8Array(64*1024);
  const stream=new ReadableStream({pull(controller){sent+=chunk.length;controller.enqueue(chunk);},cancel(){cancelled=true;}},{highWaterMark:0});
  const headers={'Content-Type':'image/jpeg'};if(declared!==null)headers['Content-Length']=declared;
  const response=new Response(stream,{headers});
  await assert.rejects(readArtworkBlob(response),/Invalid artwork/);
  assert.equal(sent,8*1024*1024+chunk.length);assert.equal(cancelled,true);assert.equal(stream.locked,false);
});

test('known oversized image and non-image error body are cancelled without reading',async()=>{
  for(const options of [{headers:{'Content-Type':'image/webp','Content-Length':String(8*1024*1024+1)}},{status:500,headers:{'Content-Type':'text/html'}}]){
    let reads=0,cancelled=false;
    const stream=new ReadableStream({pull(){reads++;},cancel(){cancelled=true;}},{highWaterMark:0});
    await assert.rejects(readArtworkBlob(new Response(stream,options)),/Invalid artwork/);
    assert.equal(reads,0);assert.equal(cancelled,true);assert.equal(stream.locked,false);
  }
});

test('broken response releases its reader and the next image can still load',async()=>{
  let reads=0;
  const stream=new ReadableStream({pull(controller){if(reads++===0)controller.enqueue(new Uint8Array([1,2]));else controller.error(Error('connection lost'));}},{highWaterMark:0});
  await assert.rejects(readArtworkBlob(new Response(stream,{headers:{'Content-Type':'image/png'}})),/connection lost/);
  assert.equal(stream.locked,false);
  const blob=await readArtworkBlob(new Response(new Blob(['next'],{type:'image/webp'})));
  assert.equal(await blob.text(),'next');
});
