import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import test from 'node:test';
import {transform} from 'esbuild';

const source=await readFile(new URL('../src/playback/originalJPEGViewport.ts',import.meta.url),'utf8');
const {code}=await transform(source,{loader:'ts',format:'esm'});
const {decodeOriginalJPEGForViewport:decode}=await import('data:text/javascript;base64,'+Buffer.from(code).toString('base64'));
const viewport={sourceWidth:8934,sourceHeight:12853,viewportWidth:374,viewportHeight:704,dpr:3};

function fixture(orientation){
  const exif=orientation===undefined?[]:[
    255,225,0,34,69,120,105,102,0,0,
    73,73,42,0,8,0,0,0,1,0,18,1,3,0,1,0,0,0,orientation,0,0,0,0,0,0,0,
  ];
  return new Blob([new Uint8Array([
    255,216,...exif,255,192,0,17,8,50,53,34,230,3,1,34,0,2,17,1,3,17,1,
    255,218,0,12,3,1,0,2,17,3,17,0,63,0,32,255,217,
  ])],{type:'image/jpeg'});
}

function fakeDecoder(t,{decodeFrame,secure=true,available=true}={}){
  let init,decoderCloses=0,frameCloses=0,constructs=0;
  const frame={codedWidth:1117,codedHeight:1607,displayWidth:1117,displayHeight:1607,close(){frameCloses++;}};
  const result={image:frame,complete:true};
  const before={decoder:globalThis.ImageDecoder,secure:globalThis.isSecureContext};
  globalThis.isSecureContext=secure;
  globalThis.ImageDecoder=available?class {
    static async isTypeSupported(type){return type==='image/jpeg';}
    constructor(options){init=options;constructs++;}
    close(){decoderCloses++;}
    decode(){return decodeFrame?decodeFrame(result):Promise.resolve(result);}
  }:undefined;
  t.after(()=>{
    globalThis.ImageDecoder=before.decoder;
    globalThis.isSecureContext=before.secure;
  });
  return {frame,result,get init(){return init;},get counts(){return {constructs,decoderCloses,frameCloses};}};
}

test('uses original bytes, computes DPR-aware demand, and releases decoder and frame once',async t=>{
  const fake=fakeDecoder(t);
  const blob=fixture(1);
  const selection=await decode(blob,viewport);
  assert.equal(selection.kind,'decoded');
  assert.equal(selection.displayWidth,374);
  assert.equal(selection.displayHeight,viewport.sourceHeight*374/viewport.sourceWidth);
  assert.equal(fake.init.desiredWidth,1122);
  assert.equal(fake.init.desiredHeight,1615);
  assert.deepEqual(await new Response(fake.init.data).arrayBuffer(),await blob.arrayBuffer());
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:0});
  selection.release();
  selection.release();
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:1});
});

test('requests the native one-eighth minimum when the viewport is smaller',async t=>{
  const fake=fakeDecoder(t);
  const choice=await decode(fixture(),{...viewport,dpr:1});
  assert.equal(choice.kind,'decoded');
  assert.deepEqual([fake.init.desiredWidth,fake.init.desiredHeight],[1117,1607]);
  choice.release();
});

test('rejects explicit nonidentity orientation before constructing a decoder',async t=>{
  const fake=fakeDecoder(t);
  assert.deepEqual(await decode(fixture(6),viewport),{kind:'unsupported',reason:'orientation'});
  assert.equal(fake.counts.constructs,0);
});

test('never hands over an unexpected full frame',async t=>{
  const fake=fakeDecoder(t);
  Object.assign(fake.frame,{displayWidth:8934,displayHeight:12853,codedWidth:8934,codedHeight:12853});
  assert.deepEqual(await decode(fixture(),viewport),{kind:'unsupported',reason:'unexpected_dimensions'});
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:1});
});

test('returns a capability result before requesting the source stream on insecure HTTP',async t=>{
  const fake=fakeDecoder(t,{secure:false});
  assert.deepEqual(await decode(fixture(),viewport),{kind:'unsupported',reason:'insecure_context'});
  assert.equal(fake.counts.constructs,0);
});

test('abort closes the decoder promptly and disposes a frame arriving after cancellation',async t=>{
  let finish,arrived;
  const started=new Promise(resolve=>{arrived=resolve;});
  const fake=fakeDecoder(t,{decodeFrame:frame=>new Promise(resolve=>{finish=()=>resolve(frame);arrived();})});
  const controller=new AbortController();
  const operation=decode(fixture(),viewport,controller.signal);
  await started;
  controller.abort();
  await assert.rejects(operation,{name:'AbortError'});
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:0});
  finish();
  await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:1});
});

test('abort automatically releases a frame that has already been handed over',async t=>{
  const fake=fakeDecoder(t);
  const controller=new AbortController();
  const output=await decode(fixture(),viewport,controller.signal);
  assert.equal(output.kind,'decoded');
  controller.abort();
  output.release();
  assert.deepEqual(fake.counts,{constructs:1,decoderCloses:1,frameCloses:1});
});
