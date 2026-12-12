const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path'),crypto=require('node:crypto');
const {CoreMedia}=require('../core-media.cjs');
const hash=b=>crypto.createHash('sha256').update(b).digest('hex');
async function setup(t){const dir=await fs.mkdtemp(path.join(os.tmpdir(),'musiccore-core-media-'));t.after(()=>fs.rm(dir,{recursive:true,force:true}));return new CoreMedia(dir);}
const item={id:'server-profile',kind:'core',url:'https://core.invalid'},id='01010101-0101-4101-8101-010101010101';
function spec(b){const sha256=hash(b);return {id,sha256,bytes:b.length,content_url:'/api/offline/assets/'+id+'/content?revision='+sha256};}
test('completed original passes SHA verification, survives reopen and stays isolated from another account',async t=>{
 const media=await setup(t),b=Buffer.from('complete original'),s=spec(b);let requests=0;
 const net={fetch:async(url,init)=>{requests++;assert.equal(url.origin,item.url);assert.equal(init.headers.get('Authorization'),'Bearer fixture');return new Response(b);}};
 assert.deepEqual(await media.download(item,'fixture',s,1024,net),{bytes:b.length,sha256:s.sha256});
 assert.match(await media.ticket(item,'fixture',s.sha256,s.bytes),/^music-core-file:\/\/player\/stream\?/);
 assert.equal(await media.ticket(item,'another-account',s.sha256,s.bytes),null);
 assert.deepEqual(await media.download(item,'fixture',s,1024,net),{bytes:b.length,sha256:s.sha256});assert.equal(requests,1);
 const reopened=new CoreMedia(path.dirname(media.root));assert.ok(await reopened.ticket(item,'fixture',s.sha256,s.bytes));
});
test('truncated and same-size corrupt downloads never become playable files',async t=>{
 const media=await setup(t),b=Buffer.from('complete original'),s=spec(b);
 for(const wrong of [b.subarray(0,4),Buffer.alloc(b.length,2)]){
  await assert.rejects(media.download(item,'fixture',s,1024,{fetch:async()=>new Response(wrong)}));
  assert.equal(await media.ticket(item,'fixture',s.sha256,s.bytes),null);
  assert.deepEqual(await fs.readdir(path.dirname(media.file(media.scope(item,'fixture'),s.sha256))),[]);
 }
});
test('modified saved file, symlink and arbitrary download URL are rejected',async t=>{
 const media=await setup(t),b=Buffer.from('complete original'),s=spec(b),net={fetch:async()=>new Response(b)};
 await media.download(item,'fixture',s,1024,net);assert.ok(await media.ticket(item,'fixture',s.sha256,s.bytes));
 const file=media.file(media.scope(item,'fixture'),s.sha256);await fs.writeFile(file,Buffer.alloc(b.length,4));
 await assert.rejects(media.ticket(item,'fixture',s.sha256,s.bytes),/손상/);
 await fs.unlink(file);const target=file+'.target';await fs.writeFile(target,b);await fs.symlink(target,file);
 await assert.rejects(media.ticket(item,'fixture',s.sha256,s.bytes));
 await assert.rejects(media.download(item,'fixture',{...s,content_url:'https://elsewhere.invalid/private'},1024,net),/경로/);
});
test('quota and cleanup preserve retained songs in this account and every other account',async t=>{
 const media=await setup(t),a=spec(Buffer.from('a')),b=spec(Buffer.from('bb')),net={fetch:async url=>new Response(url.search.includes(a.sha256)?Buffer.from('a'):Buffer.from('bb'))};
 await media.download(item,'fixture',a,2,net);
 await assert.rejects(media.download(item,'fixture',b,2,net),/한도/);
 await media.download(item,'other',b,1024,net);await media.trim(item,'fixture',[]);
 assert.equal(await media.ticket(item,'fixture',a.sha256),null);assert.ok(await media.ticket(item,'other',b.sha256));
});
test('embedded Core changing its loopback port preserves originals without sharing a different local identity',async t=>{
 const media=await setup(t),b=Buffer.from('local original'),s=spec(b),first={id:'local-engine',kind:'local',url:'http://127.0.0.1:10001'};
 await media.download(first,'fixture',s,1024,{fetch:async()=>new Response(b)});
 assert.ok(await media.ticket({...first,url:'http://127.0.0.1:10002'},'fixture',s.sha256,s.bytes));
 assert.equal(await media.ticket({...first,id:'different-engine'},'fixture',s.sha256,s.bytes),null);
 assert.equal(await media.ticket(first,'different-identity',s.sha256,s.bytes),null);
});
test('targeted pruning removes only the acknowledged revision in the selected account',async t=>{
 const media=await setup(t),a=spec(Buffer.from('old')),b=spec(Buffer.from('keep'));
 for(const [user,revision,bytes] of [['fixture',a,'old'],['fixture',b,'keep'],['other',a,'old']]){
  await media.download(item,user,revision,1024,{fetch:async()=>new Response(bytes)});
 }
 const partial=user=>media.file(media.scope(item,user),b.sha256)+'.aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee.partial';
 await fs.writeFile(partial('fixture'),'interrupted');
 await fs.writeFile(partial('other'),'interrupted');
 assert.deepEqual(await media.prune(item,'fixture',[a.sha256]),[a.sha256]);
 assert.deepEqual(await media.prune(item,'fixture',[a.sha256]),[a.sha256]);
 assert.equal(await media.ticket(item,'fixture',a.sha256),null);
 assert.ok(await media.ticket(item,'fixture',b.sha256));
 assert.ok(await media.ticket(item,'other',a.sha256));
 await assert.rejects(fs.stat(partial('fixture')),{code:'ENOENT'});
 assert.equal(await fs.readFile(partial('other'),'utf8'),'interrupted');
 await fs.writeFile(partial('fixture'),'interrupted');
 const c=spec(Buffer.from('new'));
 await media.download(item,'fixture',c,1024,{fetch:async()=>new Response('new')});
 await assert.rejects(fs.stat(partial('fixture')),{code:'ENOENT'});
 assert.ok(await media.ticket(item,'fixture',b.sha256));
});
test('repairing a corrupt original verifies new bytes before replacement and counts quota once',async t=>{
 const media=await setup(t),b=Buffer.from('complete original'),s=spec(b),net={fetch:async()=>new Response(b)};
 await media.download(item,'fixture',s,b.length,net);
 const file=media.file(media.scope(item,'fixture'),s.sha256);
 for(const corrupt of [Buffer.alloc(b.length,7),Buffer.from('short')]) {
  await fs.writeFile(file,corrupt);
  await assert.rejects(media.download(item,'fixture',s,b.length,{fetch:async()=>new Response(Buffer.alloc(b.length,8))}));
  assert.deepEqual(await fs.readFile(file),corrupt);
  assert.deepEqual(await media.download(item,'fixture',s,b.length,net),{bytes:b.length,sha256:s.sha256});
  assert.ok(await media.ticket(item,'fixture',s.sha256,s.bytes));
 }
});

test('retry treats a verified-cache corruption as a miss while regular playback still rejects it',async t=>{
 const media=await setup(t),bytes=Buffer.from('verified original'),s=spec(bytes);
 let requests=0;
 const net={fetch:async()=>{requests++;return new Response(bytes);}};
 await media.download(item,'fixture',s,1024,net);
 const file=media.file(media.scope(item,'fixture'),s.sha256);
 await fs.writeFile(file,Buffer.alloc(bytes.length,4));
 await assert.rejects(media.ticket(item,'fixture',s.sha256,s.bytes),{code:'MUSIC_MEDIA_CORRUPT'});
 assert.equal(await media.ticket(item,'fixture',s.sha256,s.bytes,true),null);
 await media.download(item,'fixture',s,1024,net);
 assert.ok(await media.ticket(item,'fixture',s.sha256,s.bytes,true));
 assert.equal(requests,2);
 await fs.unlink(file);const target=file+'.target';await fs.writeFile(target,bytes);await fs.symlink(target,file);
 await assert.rejects(media.ticket(item,'fixture',s.sha256,s.bytes,true),/경로/);
});

test('an interrupted Core revision resumes after reopening and publishes only the validated original',async t=>{
 const media=await setup(t),bytes=Buffer.from('immutable original'),s=spec(bytes),prefix=5;
 const revision={'X-Content-SHA256':s.sha256};
 await assert.rejects(media.download(item,'fixture',s,1024,{fetch:async()=>new Response(bytes.subarray(0,prefix),{headers:revision})}),/중단/);
 assert.equal(await media.ticket(item,'fixture',s.sha256,s.bytes),null);
 const reopened=new CoreMedia(path.dirname(media.root));
 const part=media.file(media.scope(item,'fixture'),s.sha256)+'.resume';
 assert.deepEqual(await fs.readFile(part),bytes.subarray(0,prefix));
 const range='bytes '+prefix+'-'+(bytes.length-1)+'/'+bytes.length;
 await assert.rejects(reopened.download(item,'fixture',s,1024,{fetch:async()=>new Response(bytes.subarray(prefix),{
  status:206,headers:{...revision,'Content-Range':'bytes 0-1/2'}
 })}),/범위/);
 assert.deepEqual(await fs.readFile(part),bytes.subarray(0,prefix));
 await reopened.download(item,'fixture',s,1024,{fetch:async(_url,init)=>{
  assert.equal(init.headers.get('Range'),'bytes='+prefix+'-');
  return new Response(bytes.subarray(prefix),{status:206,headers:{...revision,'Content-Range':range}});
 }});
 assert.ok(await reopened.ticket(item,'fixture',s.sha256,s.bytes));
 assert.equal(await reopened.ticket(item,'other',s.sha256,s.bytes),null);
 await assert.rejects(fs.stat(part),{code:'ENOENT'});
});

test('staged Core bytes are discarded on cancellation or replaced when the server returns a full response',async t=>{
 const media=await setup(t),bytes=Buffer.from('complete original'),s=spec(bytes);
 const revision={'X-Content-SHA256':s.sha256};
 const interrupt=()=>assert.rejects(media.download(item,'fixture',s,1024,{fetch:async()=>new Response(bytes.subarray(0,4),{headers:revision})}),/중단/);
 const part=media.file(media.scope(item,'fixture'),s.sha256)+'.resume';
 await interrupt();
 await media.trim(item,'fixture',[s.sha256]);assert.equal((await fs.stat(part)).size,4);
 await media.prune(item,'fixture',[s.sha256]);await assert.rejects(fs.stat(part),{code:'ENOENT'});
 await interrupt();
 await media.download(item,'fixture',s,1024,{fetch:async(_url,init)=>{
  assert.equal(init.headers.get('Range'),'bytes=4-');
  return new Response(bytes,{headers:revision});
 }});
 assert.ok(await media.ticket(item,'fixture',s.sha256,s.bytes));
 await assert.rejects(fs.stat(part),{code:'ENOENT'});
});
