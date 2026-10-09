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
