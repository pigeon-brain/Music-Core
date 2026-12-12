const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {setTimeout:delay}=require('node:timers/promises');
const {DirectMedia}=require('../direct-media.cjs');
test('streamed offline media enforces a shared disk budget, isolates accounts and cleans failed partial files',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-offline-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root),item={id:'A',kind:'subsonic',url:'https://example.test',username:'user',auth:'password'};
 let calls=0;const net={fetch:async()=>{calls++;return new Response(new ReadableStream({start(c){for(let i=0;i<4;i++)c.enqueue(new Uint8Array(16));c.close();}}));}};
 assert.equal((await adapter.download(item,'secret','one',100,net)).bytes,64);assert.equal((await fs.stat(adapter.file('A','one'))).size,64);
 assert.equal((await adapter.download(item,'secret','one',100,net)).bytes,64);assert.equal(calls,1);
 await assert.rejects(adapter.download(item,'secret','two',100,net),/한도/);assert.equal((await fs.readdir(adapter.folder('A'))).length,1);
 assert.equal(await adapter.ticket('B','one'),null);assert.match(await adapter.ticket('A','one'),/offline=1/);
 await adapter.trim('A',[]);assert.equal(await adapter.ticket('A','one'),null);
});
test('new direct providers download with native credentials into isolated offline media',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-source-offline-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root),item={id:'JF',kind:'jellyfin',url:'https://example.test/jf'};let calls=0;
 const net={fetch:async(url,init)=>{calls++;assert.equal(new URL(url).pathname,'/jf/Audio/song/stream');assert.equal(new URL(url).searchParams.get('static'),'true');assert.equal(init.headers.get('X-Emby-Token'),'test-native-secret');return new Response('audio');}};
 assert.equal((await adapter.download(item,'test-native-secret','song',100,net)).bytes,5);assert.equal(await fs.readFile(adapter.file(item.id,'song'),'utf8'),'audio');assert.equal(calls,1);assert.equal(await adapter.ticket('other','song'),null);assert.match(await adapter.ticket(item.id,'song'),/offline=1/);
 await adapter.trim(item.id,[]);assert.equal(await adapter.ticket(item.id,'song'),null);
});
test('targeted pruning is idempotent and preserves other IDs and accounts',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-retired-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root);
 for(const [scope,id] of [['A','old'],['A','keep'],['B','old']]){
  await fs.mkdir(adapter.folder(scope),{recursive:true});await fs.writeFile(adapter.file(scope,id),'audio');
 }
 const partial=(scope,id)=>adapter.file(scope,id)+'.aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee.partial';
 const other=adapter.file('A','old')+'.unknown.partial';
 for(const file of [partial('A','old'),partial('A','keep'),partial('B','old'),other])await fs.writeFile(file,'interrupted');
 assert.deepEqual(await adapter.prune('A',['old']),['old']);
 assert.deepEqual(await adapter.prune('A',['old']),['old']);
 assert.equal(await adapter.ticket('A','old'),null);
 assert.ok(await adapter.ticket('A','keep'));
 assert.ok(await adapter.ticket('B','old'));
 for(const file of [partial('A','old'),partial('A','keep')])await assert.rejects(fs.stat(file),{code:'ENOENT'});
 for(const file of [partial('B','old'),other])assert.equal(await fs.readFile(file,'utf8'),'interrupted');
});
test('cache cleanup waits for an active writer and keeps a completed resume file',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-partial-lock-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root),item={id:'A',kind:'subsonic',url:'https://example.test',username:'fixture'};
 const key='direct-original:'+'a'.repeat(64);
 let stream;
 const net={fetch:async()=>new Response(new ReadableStream({start(controller){stream=controller;stream.enqueue(new Uint8Array([1,2,3]));}}))};
 const write=adapter.download(item,'fixture','song',100,net,undefined,{cacheKey:key});
 try{
  let names=[];
  for(let attempt=0;attempt<100&&!names.some(name=>name.endsWith('.partial'));attempt++){
   await delay(5);names=await fs.readdir(adapter.folder('A')).catch(error=>{if(error.code==='ENOENT')return [];throw error;});
  }
  assert.ok(names.some(name=>name.endsWith('.partial')));
  const trim=adapter.trim('A',[key]);
  const prune=adapter.prune('A',['retired']);
  try{assert.equal(await Promise.race([Promise.all([trim,prune]).then(()=>true),delay(30,false)]),false);}
  finally{stream.close();stream=null;await Promise.all([write,trim,prune]);}
 }finally{stream?.close();await write;}
 assert.deepEqual([...await fs.readFile(adapter.file('A',key))],[1,2,3]);
 assert.equal((await fs.readdir(adapter.folder('A'))).length,1);
});
test('a new download queued after pruning does not reuse the file being removed',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-partial-retry-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root),item={id:'A',kind:'subsonic',url:'https://example.test',username:'fixture'};
 let started,release,calls=0;
 const pending=new Promise(resolve=>{started=resolve;}),gate=new Promise(resolve=>{release=resolve;});
 const net={fetch:async()=>{
  if(++calls===1){started();await gate;return new Response('old');}
  return new Response('replacement');
 }};
 const first=adapter.download(item,'fixture','song',100,net);
 await pending;
 const prune=adapter.prune('A',['song']);
 const retry=adapter.download(item,'fixture','song',100,net);
 release();
 await Promise.all([first,prune,retry]);
 assert.equal(calls,2);
 assert.equal(await fs.readFile(adapter.file('A','song'),'utf8'),'replacement');
});
test('a changed file stages under its version key and downloads by the original server ID',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-revision-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const media=new DirectMedia(root),item={id:'scope',kind:'subsonic',url:'https://example.test',username:'fixture',transport:{headers:[{name:'Cache-Control',value:'max-age=3600'}]}};
 const key='direct-original:'+'a'.repeat(64),options={cacheKey:key,expectedBytes:4};
 let payload='old',mime='audio/flac';
 const net={fetch:async(address,options)=>{
  const url=new URL(address);
  assert.equal(url.searchParams.get('id'),'song');assert.equal(url.searchParams.get('format'),'raw');
  assert.equal(options.cache,'no-store');assert.equal(options.headers.get('Cache-Control'),'no-cache, no-store');
  return new Response(payload,{headers:{'content-type':mime}});
 }};
 await media.download(item,'fixture','song',20,net);
 await assert.rejects(media.download(item,'fixture','song',20,net,undefined,options),/원본 크기/);
 assert.equal(await media.ticket(item.id,key),null);
 payload='fail';mime='application/json';
 await assert.rejects(media.download(item,'fixture','song',20,net,undefined,options),/원본 대신 오류 문서/);
 assert.equal(await media.ticket(item.id,key),null);
 payload='new!';mime='audio/flac';
 assert.deepEqual(await media.download(item,'fixture','song',20,net,undefined,options),{bytes:4});
 const ticket=new URL(await media.ticket(item.id,key),'https://player.invalid');
 assert.equal(ticket.searchParams.get('id'),key);
 assert.equal(await fs.readFile(media.file(item.id,'song'),'utf8'),'old');
 assert.equal(await fs.readFile(media.file(item.id,key),'utf8'),'new!');
});

test('pending original ticket rejects a truncated cache and size-checked download repairs it',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-truncated-direct-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const media=new DirectMedia(root),item={id:'account',kind:'subsonic',url:'https://example.test',username:'fixture'};
 const bytes=Buffer.from('verified original');
 let requests=0;
 const net={fetch:async()=>{requests++;return new Response(bytes);}};
 await media.download(item,'fixture','song',1024,net);
 const file=media.file(item.id,'song');
 await fs.truncate(file,1);
 assert.equal(await media.ticket(item.id,'song',bytes.length),null);
 await media.download(item,'fixture','song',1024,net,undefined,{expectedBytes:bytes.length});
 assert.deepEqual(await fs.readFile(file),bytes);
 assert.ok(await media.ticket(item.id,'song',bytes.length));
 assert.equal(requests,2);
});

test('repair treats a same-size symlink as a cache miss and leaves its target untouched',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-symlink-direct-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const media=new DirectMedia(root),item={id:'account',kind:'subsonic',url:'https://example.test',username:'fixture'};
 const bytes=Buffer.from('verified original'),outside=path.join(root,'outside.audio');
 await fs.writeFile(outside,Buffer.alloc(bytes.length,4));
 await fs.mkdir(media.folder(item.id),{recursive:true});
 const file=media.file(item.id,'song');
 await fs.symlink(outside,file);
 assert.equal(await media.ticket(item.id,'song',bytes.length),null);
 let requests=0;
 const net={fetch:async()=>{requests++;return new Response(bytes);}};
 await media.download(item,'fixture','song',1024,net,undefined,{expectedBytes:bytes.length});
 assert.equal(requests,1);
 assert.ok((await fs.lstat(file)).isFile());
 assert.deepEqual(await fs.readFile(file),bytes);
 assert.deepEqual(await fs.readFile(outside),Buffer.alloc(bytes.length,4));
});
