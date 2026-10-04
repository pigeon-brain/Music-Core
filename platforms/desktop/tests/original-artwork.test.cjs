const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {pathToFileURL}=require('node:url');
const {originalArtwork,inspect,MAX_BYTES}=require('../original-artwork.cjs');
const {install}=require('../player-protocol.cjs');
function png(width=1600,height=1200){const data=Buffer.alloc(33);Buffer.from([137,80,78,71,13,10,26,10]).copy(data);data.writeUInt32BE(13,8);data.write('IHDR',12);data.writeUInt32BE(width,16);data.writeUInt32BE(height,20);return data;}
function handler(current,net={fetch(){throw Error('Unexpected fetch');}}){let handle;install({registerFileProtocol(){},handle(_scheme,fn){handle=fn;}},net,os.tmpdir(),()=>current);return handle;}

test('embedded and folder originals return exact encoded bytes without decoding, resizing or retaining thumbnails',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-original-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const data=png(),file=path.join(dir,'folder.png');await fs.writeFile(file,data);
 for(const cover of [{data,mime:'image/jpeg'},{url:pathToFileURL(file).href}]){
  const current={item:{id:'library',kind:'files'},nativeImage:new Proxy({}, {get(){throw Error('Original must never touch nativeImage');}}),files:{async artwork(item,id,original){assert.equal(item.id,'library');assert.equal(id,'song');assert.equal(original,true);return cover;}}};
  const response=await handler(current)(new Request('music-core://player/api/assets/song/artwork?size=0'));
  assert.equal(response.status,200);assert.equal(response.headers.get('Content-Type'),'image/png');assert.equal(response.headers.get('Cache-Control'),'no-store');assert.equal(response.headers.get('X-Content-Type-Options'),'nosniff');assert.deepEqual(Buffer.from(await response.arrayBuffer()),data);
 }
 const cancelled=new AbortController();cancelled.abort();await assert.rejects(originalArtwork({data},cancelled.signal),{name:'AbortError'});
});

test('original size and dimensions are bounded without decoding',async t=>{
 assert.equal(await originalArtwork({data:png(10000,10000)}),null);
 assert.equal(await originalArtwork({data:Buffer.from('<svg></svg>')}),null);
 assert.equal(inspect(png(4000,5000)).width,4000);
 assert.equal(inspect(png(4001,5000)),null);
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-original-limit-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const file=path.join(dir,'too-large.png');const fd=await fs.open(file,'w');await fd.truncate(MAX_BYTES+1);await fd.close();
 assert.equal(await originalArtwork({url:pathToFileURL(file).href}),null);
 const jpeg=Buffer.from([255,216,255,224,0,4,0,0,255,194,0,8,8,3,32,6,64,1]);
 assert.deepEqual(inspect(jpeg),{mime:'image/jpeg',width:1600,height:800});
 const webp=Buffer.alloc(30);webp.write('RIFF');webp.write('WEBP',8);webp.write('VP8X',12);webp.writeUIntLE(1599,24,3);webp.writeUIntLE(799,27,3);
 assert.deepEqual(inspect(webp),{mime:'image/webp',width:1600,height:800});
 const lossless=Buffer.alloc(30);lossless.write('RIFF');lossless.write('WEBP',8);lossless.write('VP8L',12);lossless[20]=47;lossless.writeUInt32LE(1599|(799<<14),21);
 assert.deepEqual(inspect(lossless),{mime:'image/webp',width:1600,height:800});
 const lossy=Buffer.alloc(30);lossy.write('RIFF');lossy.write('WEBP',8);lossy.write('VP8 ',12);lossy.set([157,1,42],23);lossy.writeUInt16LE(1600,26);lossy.writeUInt16LE(800,28);
 assert.deepEqual(inspect(lossy),{mime:'image/webp',width:1600,height:800});
});

test('direct Subsonic originals omit upstream size and bypass HTTP cache while thumbnails keep their requested size',async()=>{
 const calls=[],current={item:{id:'remote',kind:'subsonic',url:'https://example.test',username:'listener'},secret:'secret'};
 const handle=handler(current,{fetch:async(url,init)=>{calls.push({url,init});return new Response(png(),{headers:{'Content-Type':'image/png','Cache-Control':'private, max-age=3600','ETag':'tag'}});}});
 const response=await handle(new Request('music-core://player/api/assets/album/artwork?size=0',{headers:{Authorization:'Bearer unrelated'}}));
 assert.equal(calls[0].url.searchParams.get('id'),'album');assert.equal(calls[0].url.searchParams.get('size'),null);assert.equal(calls[0].init.cache,'no-store');assert.equal(calls[0].init.headers.get('Cache-Control'),'no-store');assert.equal(calls[0].init.headers.get('Authorization'),null);assert.equal(response.headers.get('Cache-Control'),'no-store');assert.equal(response.headers.get('ETag'),null);assert.equal((await response.arrayBuffer()).byteLength,png().length);
 await handle(new Request('music-core://player/api/assets/album/artwork?size=960'));
 assert.equal(calls[1].url.searchParams.get('size'),'960');assert.equal(calls[1].init.cache,undefined);
});

test('local thumbnails continue using bounded JPEG conversion and retain only thumbnail cache',async()=>{
 let decodes=0;const cover={data:png()};
 const current={item:{id:'library',kind:'files'},files:{artwork:async(_item,_id,original)=>{assert.equal(original,false);return cover;}},nativeImage:{createFromBuffer(){decodes++;return {isEmpty:()=>false,getSize:()=>({width:1600,height:1200}),resize({width}){assert.equal(width,384);return {toJPEG:()=>Buffer.from('thumbnail')};}};}}};
 const handle=handler(current);
 for(let n=0;n<2;n++){const response=await handle(new Request('music-core://player/api/assets/song/artwork?size=384'));assert.equal(response.headers.get('Content-Type'),'image/jpeg');assert.equal(await response.text(),'thumbnail');}
 assert.equal(decodes,1);
});

test('local embedded artwork requests use original byte bounds only when explicitly requested',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-original-metadata-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const {LocalFiles}=require('../local-files.cjs'),calls=[],data=png();
 const adapter={file:async()=>path.join(dir,'song.flac'),metadata:{read:async(file,cover)=>{calls.push({file,cover});return {data,mime:'image/png'};}}};
 assert.deepEqual(await LocalFiles.prototype.artwork.call(adapter,{id:'scope'},'song',true),{data,mime:'image/png'});
 await LocalFiles.prototype.artwork.call(adapter,{id:'scope'},'song');
 assert.equal(calls[0].cover,'original');assert.equal(calls[1].cover,true);
});
