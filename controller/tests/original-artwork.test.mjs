import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
async function compiled(path){
 const result=await build({entryPoints:[fileURLToPath(new URL(path,import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
 return import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].contents).toString('base64')}`);
}
const {fetchOriginalArtwork,loadOriginalArtwork}=await compiled('../src/playback/originalArtwork.ts');
const {originalArtworkDimensions}=await compiled('../src/playback/originalArtworkDimensions.ts');
const png=(width=2000,height=2000)=>{
 const bytes=new Uint8Array(33),view=new DataView(bytes.buffer);
 bytes.set([137,80,78,71,13,10,26,10]);view.setUint32(8,13);bytes.set([73,72,68,82],12);
 view.setUint32(16,width);view.setUint32(20,height);return new Blob([bytes],{type:'image/png'});
};
const webp=(kind,width,height)=>{
 const length=kind==='VP8L'?5:10,bytes=new Uint8Array(20+length+(length%2)),view=new DataView(bytes.buffer);
 bytes.set(Buffer.from('RIFF'),0);view.setUint32(4,bytes.length-8,true);bytes.set(Buffer.from('WEBP'+kind),8);view.setUint32(16,length,true);
 if(kind==='VP8X'){const w=width-1,h=height-1;bytes.set([w&255,w>>8&255,w>>16,h&255,h>>8&255,h>>16],24);}
 if(kind==='VP8 '){bytes.set([157,1,42],23);view.setUint16(26,width,true);view.setUint16(28,height,true);}
 if(kind==='VP8L'){bytes[20]=47;view.setUint32(21,(width-1)|((height-1)<<14),true);}
 return new Blob([bytes],{type:'image/webp'});
};
test('viewer fetch is original, authenticated and no-store; reopening never reuses URL or request',async()=>{
 const calls=[],created=[],revoked=[];
 globalThis.fetch=async(...args)=>{calls.push(args);return new Response(png());};
 const create=URL.createObjectURL,revoke=URL.revokeObjectURL;
 URL.createObjectURL=blob=>{const url=`blob:original-${created.length}`;created.push([url,blob.size]);return url;};URL.revokeObjectURL=url=>revoked.push(url);
 try{
  for(let i=0;i<3;i++){
   const request=loadOriginalArtwork('id/escaped','secret','user');assert.equal(await request.loaded,`blob:original-${i}`);
   assert.equal(request.original.width,2000);assert.equal(request.original.height,2000);
   assert.equal(request.original.blob.size,png().size);
   request.release();request.release();assert.equal(request.original,null);
  }
  assert.equal(calls.length,3);assert.equal(created.length,3);assert.deepEqual(revoked,created.map(([url])=>url));
  for(const [url,options] of calls){assert.equal(url,'/api/assets/id%2Fescaped/artwork?size=0');assert.equal(options.cache,'no-store');assert.equal(options.redirect,'error');assert.equal(options.headers.Authorization,'Bearer secret');assert.equal(options.headers['X-Music-User'],'user');assert.equal(options.signal.aborted,true);}
 }finally{URL.createObjectURL=create;URL.revokeObjectURL=revoke;}
});
test('closed pending viewer cancels a late native response without creating an URL',async()=>{
 let finish,cancelled=false;
 globalThis.fetch=()=>new Promise(resolve=>finish=resolve);
 const request=loadOriginalArtwork('late','','');request.release();
 finish(new Response(new ReadableStream({cancel(){cancelled=true;}},{highWaterMark:0}),{headers:{'Content-Type':'image/png'}}));
 await assert.rejects(request.loaded,{name:'AbortError'});assert.equal(cancelled,true);
});
test('close aborts body reader even when transport ignores signal',async()=>{
 let cancelled=false,reading;
 const started=new Promise(resolve=>reading=resolve);
 globalThis.fetch=async()=>new Response(new ReadableStream({pull(){reading();},cancel(){cancelled=true;}},{highWaterMark:0}),{headers:{'Content-Type':'image/png'}});
 const request=loadOriginalArtwork('stream','','');await started;request.release();
 await assert.rejects(request.loaded,{name:'AbortError'});assert.equal(cancelled,true);
});
test('missing and giant encoded originals fail and remain retryable',async()=>{
 for(const response of [new Response(null,{status:404}),new Response(null,{status:204}),new Response(png(),{headers:{'Content-Length':String(32*1024*1024+1)}})]){
  globalThis.fetch=async()=>response;
  const request=loadOriginalArtwork('error','','');await assert.rejects(request.loaded);request.release();
 }
 globalThis.fetch=async()=>new Response(png());const retry=loadOriginalArtwork('error','','');assert.ok((await retry.loaded).startsWith('blob:'));retry.release();
});
test('original accepts more than thumbnail byte budget and bounds unknown streaming length at32MiB',async()=>{
 const body=new Blob([png(2000,2000),new Uint8Array(9*1024*1024)],{type:'image/png'});
 globalThis.fetch=async()=>new Response(body);
 const accepted=loadOriginalArtwork('large-original','','');assert.ok((await accepted.loaded).startsWith('blob:'));accepted.release();
 const downloaded=await fetchOriginalArtwork('large-original','','',new AbortController().signal);
 assert.equal(downloaded.type,body.type);
 assert.deepEqual(new Uint8Array(await downloaded.arrayBuffer()),new Uint8Array(await body.arrayBuffer()));
 let sent=0,cancelled=false;const chunk=new Uint8Array(64*1024);
 globalThis.fetch=async()=>new Response(new ReadableStream({pull(controller){sent+=chunk.length;controller.enqueue(chunk);},cancel(){cancelled=true;}},{highWaterMark:0}),{headers:{'Content-Type':'image/png','Content-Length':'1'}});
 const rejected=loadOriginalArtwork('oversized-stream','','');await assert.rejects(rejected.loaded,/Invalid artwork/);rejected.release();
 assert.equal(sent,32*1024*1024+chunk.length);assert.equal(cancelled,true);
});
test('headers cap decoded images at 20MP before URL creation, with original dimensions retained',async()=>{
 assert.deepEqual(await originalArtworkDimensions(png(5000,4000)),{width:5000,height:4000});
 await assert.rejects(originalArtworkDimensions(png(5001,4000)),/dimensions/);
 for(const kind of ['VP8 ','VP8L','VP8X']){
  assert.deepEqual(await originalArtworkDimensions(webp(kind,2800,1700)),{width:2800,height:1700});
  await assert.rejects(originalArtworkDimensions(webp(kind,10000,10000)),/dimensions/);
 }
 const jpeg=new Blob([new Uint8Array([255,216,255,224,0,4,12,13,255,194,0,11,8,6,164,10,240,3,1,0,0])],{type:'image/jpeg'});
 assert.deepEqual(await originalArtworkDimensions(jpeg),{width:2800,height:1700});
 let created=0;const create=URL.createObjectURL;URL.createObjectURL=()=>{created++;return 'blob:unexpected';};
 try{globalThis.fetch=async()=>new Response(png(12000,12000));const request=loadOriginalArtwork('pixels','','');await assert.rejects(request.loaded,/dimensions/);request.release();assert.equal(created,0);}finally{URL.createObjectURL=create;}
});
test('bad encoded headers and cancellation never reach decoder',async()=>{
 for(const type of ['image/png','image/jpeg','image/webp'])await assert.rejects(originalArtworkDimensions(new Blob(['wrong'],{type})),/dimensions/);
 const abort=new AbortController();abort.abort();await assert.rejects(originalArtworkDimensions(png(),abort.signal),{name:'AbortError'});
});

test('larger originals admit only bounded complete baseline JPEG structure',async()=>{
 const jpeg=(side=6000,frame=192,tail=[255,217])=>new Blob([Uint8Array.from([
  255,216,255,frame,0,11,8,side>>8,side&255,side>>8,side&255,1,1,17,0,
  255,218,0,8,1,1,0,0,63,0,27,255,0,55,...tail
 ])],{type:'image/jpeg'});
 const blob=jpeg();
 assert.deepEqual(await originalArtworkDimensions(jpeg(10954)),{width:10954,height:10954});
 assert.deepEqual(await originalArtworkDimensions(blob),{width:6000,height:6000});
 for(const wrong of [jpeg(11000),jpeg(13001),jpeg(6000,194),jpeg(6000,192,[]),jpeg(6000,192,[255,217,0])])
  await assert.rejects(originalArtworkDimensions(wrong),/dimensions/);
 const original=URL.createObjectURL;
 URL.createObjectURL=input=>{assert.equal(input.size,blob.size);return 'blob:exact-original';};
 try{
  globalThis.fetch=async()=>new Response(blob);
  const request=loadOriginalArtwork('large-jpeg','','');assert.equal(await request.loaded,'blob:exact-original');request.release();
 }finally{URL.createObjectURL=original;}
});
