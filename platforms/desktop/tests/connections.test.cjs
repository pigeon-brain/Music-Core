const {test}=require('node:test');const assert=require('node:assert/strict');
const fs=require('node:fs');const os=require('node:os');const path=require('node:path');
const {Connections,origin}=require('../connections.cjs');
const vault={isEncryptionAvailable:()=>true,encryptString:s=>Buffer.from('vault:'+s),decryptString:b=>b.toString().slice(6)};
test('only root HTTPS and loopback HTTP addresses are accepted',()=>{
 assert.equal(origin(' https://music.example.com/ '),'https://music.example.com');
 assert.equal(origin('http://127.0.0.1:5123/'),'http://127.0.0.1:5123');
 for(const bad of ['file:///tmp','http://example.com','https://user:pass@example.com','https://example.com/api','https://example.com/?key=x'])assert.throws(()=>origin(bad));
});
test('credentials stay outside public list and persistent secrets use the OS vault',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 t.mock.method(global,'fetch',async(_url,init)=>{assert.equal(init.redirect,'error');return Response.json({user_id:'owner',file_count:0});});
 const c=new Connections(dir,vault);const a=await c.save({name:'A',url:'https://a.example',token:'example-credential-A',remember:true});c.select(a.id);
 assert.equal(c.credential(),'example-credential-A');assert.ok(!JSON.stringify(c.list(true)).includes('credential'));
 assert.ok(!fs.readFileSync(c.file,'utf8').includes('example-credential-A'));
 assert.equal(new Connections(dir,vault).credential(),'example-credential-A');
 const b=await c.save({name:'B',url:'https://b.example',token:'example-credential-B',remember:false});c.select(b.id);
 assert.equal(c.credential(),'example-credential-B');assert.equal(new Connections(dir,vault).credential(),'');
 assert.throws(()=>c.remove(b.id));c.select(a.id);c.remove(b.id);assert.equal(c.list(true).items.length,1);
});
test('failed validation leaves selected profile and its credential intact',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const mock=t.mock.method(global,'fetch',async()=>Response.json({user_id:'owner',file_count:0}));
 const c=new Connections(dir,vault);const a=await c.save({name:'A',url:'https://a.example',token:'example-token'});c.select(a.id);
 mock.mock.mockImplementation(async()=>new Response('denied',{status:401}));
 await assert.rejects(c.save({name:'B',url:'https://b.example',token:'bad'}));
 assert.equal(c.data.activeId,a.id);assert.equal(c.credential(),'example-token');assert.equal(c.data.items.length,1);
});
test('local Core can be selected before any music folder is registered',t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const c=new Connections(dir,vault);const local=c.local();
 assert.equal(local.kind,'local');assert.equal(local.url,'');
 assert.equal(c.local().id,local.id);
 c.select(local.id);
 assert.equal(new Connections(dir,vault).list(true).activeId,local.id);
});
