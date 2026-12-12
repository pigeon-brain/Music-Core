const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {pathToFileURL,fileURLToPath}=require('node:url');
const {originalArtwork,inspect,MAX_BYTES}=require('../original-artwork.cjs');
const {install}=require('../player-protocol.cjs');
function png(width=1600,height=1200){const data=Buffer.alloc(33);Buffer.from([137,80,78,71,13,10,26,10]).copy(data);data.writeUInt32BE(13,8);data.write('IHDR',12);data.writeUInt32BE(width,16);data.writeUInt32BE(height,20);return data;}
function handler(current,net={fetch(){throw Error('Unexpected fetch');}}){let handle;install({registerFileProtocol(){},handle(_scheme,fn){handle=fn;}},net,os.tmpdir(),()=>current);return handle;}

test('embedded and folder originals return exact encoded bytes and reuse a content-based decode proof',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-original-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const data=png(),file=path.join(dir,'folder.png');await fs.writeFile(file,data);
 for(const cover of [{data,mime:'image/jpeg'},{url:pathToFileURL(file).href}]){
  let decodes=0;
  const current={item:{id:'library',kind:'files'},nativeImage:{createFromBuffer(){decodes++;return {isEmpty:()=>false,getSize:()=>({width:1600,height:1200})};}},files:{async *artworkCandidates(item,id){assert.equal(item.id,'library');assert.equal(id,'song');yield cover;}}};
  const handle=handler(current),request=()=>new Request('music-core://player/api/assets/song/artwork?size=0');
  const response=await handle(request());
  assert.equal(response.status,200);assert.equal(response.headers.get('Content-Type'),'image/png');assert.equal(response.headers.get('Cache-Control'),'no-store');assert.equal(response.headers.get('X-Content-Type-Options'),'nosniff');assert.deepEqual(Buffer.from(await response.arrayBuffer()),data);
  assert.deepEqual(Buffer.from(await (await handle(request())).arrayBuffer()),data);
  assert.equal(decodes,1);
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
 const current={item:{id:'library',kind:'files'},files:{async *artworkCandidates(){yield cover;}},nativeImage:{createFromBuffer(){decodes++;return {isEmpty:()=>false,getSize:()=>({width:1600,height:1200}),resize({width}){assert.equal(width,384);return {toJPEG:()=>Buffer.from('thumbnail')};}};}}};
 const handle=handler(current);
 for(let n=0;n<2;n++){const response=await handle(new Request('music-core://player/api/assets/song/artwork?size=384'));assert.equal(response.headers.get('Content-Type'),'image/jpeg');assert.equal(await response.text(),'thumbnail');}
 assert.equal(decodes,1);
});

test('local artwork sizes share the same ordered file and embedded source candidates',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-original-metadata-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const {LocalFiles}=require('../local-files.cjs'),calls=[],data=png();
 const adapter={file:async()=>path.join(dir,'song.flac'),metadata:{read:async(file,cover)=>{calls.push({file,cover});return {data,mime:'image/png'};}}};
 const candidates=await Array.fromAsync(LocalFiles.prototype.artworkCandidates.call(adapter,{id:'scope'},'song'));
 assert.deepEqual(candidates.slice(0,4).map(candidate=>path.basename(fileURLToPath(candidate.url))),['cover.jpg','folder.jpg','cover.png','folder.png']);
 assert.deepEqual(candidates.at(-1),{data,mime:'image/png'});
 assert.equal(calls[0].cover,'original');
});

test('oversized local JPEG is explicitly unsupported without a native bitmap allocation',async()=>{
 const data=Buffer.from([255,216,255,192,0,11,8,23,112,23,112,1,1,17,0]);
 const current={item:{id:'library',kind:'files'},files:{async *artworkCandidates(){yield {data};}},
  nativeImage:new Proxy({}, {get(){throw Error('oversized JPEG reached nativeImage');}})};
 const handle=handler(current);
 for(const size of [0,384]){
  const response=await handle(new Request('music-core://player/api/assets/song/artwork?size='+size));
  assert.equal(response.status,415);
 }
});

test('both artwork sizes skip undecodable and oversized folder covers and select the same encoded source',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-artwork-choice-'));
 t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const paths=['cover.jpg','folder.jpg','cover.png'].map(name=>path.join(dir,name));
 const invalid=png(22,20),large=png(6000,6000),good=png(200,130);
 await Promise.all(paths.map((file,index)=>fs.writeFile(file,[invalid,large,good][index])));
 const {LocalFiles}=require('../local-files.cjs');
 const files={file:async()=>path.join(dir,'track.flac'),artworkCandidates:LocalFiles.prototype.artworkCandidates,metadata:{
  async read(){assert.fail('valid folder cover must avoid reading embedded tags');},
 }};
 const nativeImage={createFromBuffer(input){
  if(input.equals(invalid))return {isEmpty:()=>true};
  assert.deepEqual(input,good);
  return {isEmpty:()=>false,getSize:()=>({width:200,height:130}),resize:()=>({toJPEG:()=>Buffer.from('selected-good')})};
 }};
 for(const sizes of [[0,384,960],[960,384,0]]){
  const handle=handler({item:{id:'scope-a',kind:'files'},files,nativeImage});
  for(const size of sizes){
   const response=await handle(new Request('music-core://player/api/assets/song/artwork?size='+size));
   assert.equal(response.status,200);
   const data=Buffer.from(await response.arrayBuffer());
   assert.deepEqual(data,size?Buffer.from('selected-good'):good);
  }
 }
});

test('raw reader rejects an in-place same-size change and a substituted path while reading',async t=>{
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-artwork-identity-'));
 t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 const file=path.join(dir,'cover.png'),data=Buffer.concat([png(),Buffer.alloc(128*1024)]);
 const originalOpen=fs.open,changed=Buffer.from(data);
 changed[changed.length-1]=42;
 for(const replace of [false,true]){
  await fs.writeFile(file,data);
  const mock=t.mock.method(fs,'open',async(...args)=>{
   const handle=await originalOpen(...args);
   if(args[0]===file){
    const read=handle.read.bind(handle);
    let modified=false;
    handle.read=async(...options)=>{
     const result=await read(...options);
     if(!modified){
      modified=true;
      if(replace){
       await fs.writeFile(file+'.replacement',changed);
       await fs.rename(file+'.replacement',file);
      }else{
       const writer=await originalOpen(file,'r+');
       try{await writer.write(changed.subarray(-1),0,1,changed.length-1);}finally{await writer.close();}
      }
     }
     return result;
    };
   }
   return handle;
  });
  try{assert.equal(await originalArtwork({url:pathToFileURL(file).href}),null);}
  finally{mock.mock.restore();}
 }
});

test('one open response owns the buffer budget, cancel releases it and scope changes invalidate queued originals',async()=>{
 const data=Buffer.concat([png(),Buffer.alloc(128*1024)]);
 const calls=[];
 function connection(id){
  return {item:{id,kind:'files',url:id},nativeImage:{createFromBuffer(){
   return {isEmpty:()=>false,getSize:()=>({width:1600,height:1200})};
  }},files:{async *artworkCandidates(item,track){
   assert.equal(item.id,id);calls.push([id,track]);yield {data};
  }}};
 }
 let active=connection('scope-one'),handle;
 install({registerFileProtocol(){},handle(_scheme,fn){handle=fn;}},{},os.tmpdir(),()=>active);
 const start=(id,signal)=>handle(new Request('music-core://player/api/assets/'+id+'/artwork?size=0',{signal}));
 const first=await start('first');
 let entered=false;
 const queued=start('second').then(response=>{entered=true;return response;});
 await new Promise(resolve=>setImmediate(resolve));
 assert.equal(entered,false);assert.deepEqual(calls,[['scope-one','first']]);
 const reader=first.body.getReader();
 assert.equal((await reader.read()).value.length,64*1024);
 assert.equal(entered,false);
 active=connection('scope-two');
 await assert.rejects(reader.read(),{name:'AbortError'});
 assert.equal((await queued).status,404);
 assert.deepEqual(calls,[['scope-one','first']]);
 const second=await start('second');
 const next=start('third');
 await second.body.cancel();
 assert.deepEqual(Buffer.from(await (await next).arrayBuffer()),data);
 assert.deepEqual(calls,[['scope-one','first'],['scope-two','second'],['scope-two','third']]);
});

test('file candidates never follow a linked cover outside its selected album',async t=>{
 if(process.platform==='win32')t.skip('requires a symlink fixture without administrative access');
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-artwork-scope-'));
 t.after(()=>fs.rm(dir,{recursive:true,force:true}));
 await fs.mkdir(path.join(dir,'album'));
 const outside=path.join(dir,'outside.png'),linked=path.join(dir,'album','cover.png');
 await fs.writeFile(outside,png());
 await fs.symlink(outside,linked);
 assert.equal(await originalArtwork({url:pathToFileURL(linked).href}),null);
});

test('indexed Files ownership is checked before reading any artwork candidate',async t=>{
 const {LocalFiles}=require('../local-files.cjs');
 const dir=await fs.mkdtemp(path.join(os.tmpdir(),'music-artwork-index-'));
 const root=path.join(dir,'music'),outside=path.join(dir,'external');
 await fs.mkdir(root);await fs.mkdir(outside);
 const adapter=new LocalFiles(dir),item={id:'selected',kind:'files',url:root};
 t.after(async()=>{adapter.close();await fs.rm(dir,{recursive:true,force:true});});
 const put=adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
 const denied=path.join(outside,'track.flac'),good=path.join(root,'track.flac');
 await Promise.all([fs.writeFile(denied,'music'),fs.writeFile(good,'music')]);
 put.run('foreign','cross-account',good,0,0,'seen','album','artist','track','{}');
 put.run(item.id,'out-of-root',denied,0,0,'seen','album','artist','track','{}');
 await assert.rejects(adapter.artworkCandidates(item,'cross-account').next(),/곡을 찾을 수 없습니다/);
 await assert.rejects(adapter.artworkCandidates(item,'out-of-root').next(),/음악 폴더 밖/);
});

test('HEAD releases the artwork budget immediately and writes do not enter the local reader',async()=>{
 const data=png(),calls=[];
 const current={item:{id:'scope',kind:'files'},nativeImage:{createFromBuffer(){
  return {isEmpty:()=>false,getSize:()=>({width:1600,height:1200})};
 }},files:{async *artworkCandidates(_item,id){calls.push(id);yield {data};}}};
 const handle=handler(current),url='music-core://player/api/assets/song/artwork?size=0';
 const post=await handle(new Request(url,{method:'POST'}));
 assert.equal(post.status,405);assert.equal(post.headers.get('Allow'),'GET, HEAD');assert.deepEqual(calls,[]);
 const head=await handle(new Request(url,{method:'HEAD'}));
 assert.equal(head.status,200);assert.equal(head.body,null);assert.equal(head.headers.get('Content-Length'),String(data.length));
 assert.deepEqual(Buffer.from(await (await handle(new Request(url))).arrayBuffer()),data);
});
