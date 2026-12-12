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

test('editing a direct connection for a different endpoint or account preserves the previous profile',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 t.mock.method(global,'fetch',async()=>Response.json({'subsonic-response':{status:'ok'}}));
 const c=new Connections(dir,vault);
 const values={name:'Direct',url:'https://music.example',kind:'subsonic',auth:'password',username:'listener',token:'test-password'};
 const first=await c.save(values);c.select(first.id);
 const renamed=await c.save({...values,id:first.id,name:'Renamed',token:'rotated-password'});
 assert.equal(renamed.id,first.id);
 const second=await c.save({...values,id:first.id,username:'different'});
 assert.notEqual(second.id,first.id);
 assert.equal(c.data.activeId,first.id);
 assert.equal(c.get(first.id).username,'listener');
 assert.equal(c.credential(first.id),'rotated-password');
 const third=await c.save({...values,id:second.id,username:'different',url:'https://other.example'});
 assert.notEqual(third.id,second.id);
 assert.equal(c.list(false).items.length,3);
 assert.equal(new Connections(dir,vault).get(second.id).url,'https://music.example');
});

test('verified provider identity allows token rotation while opaque tokens and changed library scopes stay separate',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 t.mock.method(global,'fetch',async(url,init)=>{
  if(url.pathname==='/Users/Me')return Response.json({Id:init.headers.get('X-Emby-Token')==='different-token'?'other-user':'owner'});
  return Response.json({'subsonic-response':{status:'ok'}});
 });
 const c=new Connections(dir,vault);
 const values={name:'Jellyfin',url:'https://music.example',kind:'jellyfin',auth:'token',token:'fixture-token',source:{libraryId:'library-a'}};
 const first=await c.save(values);
 assert.equal((await c.save({...values,id:first.id,token:'refreshed-token'})).id,first.id);
 assert.notEqual((await c.save({...values,id:first.id,token:'different-token'})).id,first.id);
 assert.notEqual((await c.save({...values,id:first.id,token:'',source:{libraryId:'library-b'}})).id,first.id);
 assert.equal(c.get(first.id).source.libraryId,'library-a');
 assert.equal(c.credential(first.id),'refreshed-token');
 const apiKey={name:'Subsonic',url:'https://music.example',kind:'subsonic',auth:'apiKey',token:'first-key'};
 const opaque=await c.save(apiKey);
 assert.equal((await c.save({...apiKey,id:opaque.id,token:''})).id,opaque.id);
 assert.notEqual((await c.save({...apiKey,id:opaque.id,token:'other-key'})).id,opaque.id);
 assert.equal(c.credential(opaque.id),'first-key');
});

test('a direct endpoint change does not send a saved proxy header to the new server',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-connections-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const calls=[];
 t.mock.method(global,'fetch',async(url,init)=>{
  calls.push([url.origin,init.headers.get('X-Auth-Token')]);
  return Response.json({'subsonic-response':{status:'ok'}});
 });
 const c=new Connections(dir,vault);
 const body={name:'Direct',url:'https://first.example',kind:'subsonic',auth:'password',username:'listener',token:'test-password'};
 const first=await c.save({...body,advanced:{headers:[{name:'X-Auth-Token',value:'fixture-proxy-token'}]}});
 const editable=c.configuration(first.id).advanced;
 assert.equal(editable.headers[0].value,'');
 assert.equal((await c.save({...body,id:first.id,advanced:editable})).id,first.id);
 assert.notEqual((await c.save({...body,id:first.id,url:'https://other.example',advanced:editable})).id,first.id);
 assert.deepEqual(calls,[['https://first.example','fixture-proxy-token'],['https://first.example','fixture-proxy-token'],['https://other.example','']]);
});
