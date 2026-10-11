const {test}=require('node:test');
const assert=require('node:assert/strict');
const http=require('node:http');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {coreStartup}=require('../core-startup.cjs');
const {ConnectionRecovery}=require('../connection-recovery.cjs');
const {Connections}=require('../connections.cjs');
async function server(t,handle){
 const value=http.createServer(handle);
 await new Promise(resolve=>value.listen(0,'127.0.0.1',resolve));
 t.after(()=>{value.closeAllConnections();value.close();});
 return {value,url:'http://127.0.0.1:'+value.address().port};
}
test('unavailable Core opens the saved player without changing the encrypted profile',async t=>{
 const {value,url}=await server(t,(_req,res)=>res.writeHead(503).end());
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-core-offline-start-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const vault={isEncryptionAvailable:()=>true,encryptString:s=>Buffer.from('fixture:'+s),decryptString:b=>b.toString().slice(8)};
 const file=path.join(dir,'connections.json');
 fs.writeFileSync(file,JSON.stringify({items:[{id:'saved',kind:'core',name:'Saved Core',url,secret:vault.encryptString('fixture-token').toString('base64')}],activeId:'saved'}));
 const before=fs.readFileSync(file,'utf8'),profiles=new Connections(dir,vault);let playerOpened=0,recoveryOpened=0;
 const recovery=new ConnectionRecovery({showRecovery:async()=>recoveryOpened++,connect:async id=>{
  const item=profiles.data.items.find(item=>item.id===id);
  assert.equal((await coreStartup(item,profiles.credential(id),item.url)).online,false);
  playerOpened++;
 }});t.after(()=>recovery.close());
 assert.equal((await recovery.select('saved')).connected,true);
 assert.equal(playerOpened,1);assert.equal(recoveryOpened,0);assert.equal(recovery.timer,null);
 assert.equal(fs.readFileSync(file,'utf8'),before);
 assert.equal(new Connections(dir,vault).credential('saved'),'fixture-token');
 await new Promise(resolve=>value.close(resolve));
 assert.deepEqual(await coreStartup({url},'fixture-token',url),{online:false});
});
test('successful startup authenticates the stored endpoint and releases its status response',async t=>{
 const {url}=await server(t,(req,res)=>{
  assert.equal(req.url,'/api/status');assert.equal(req.headers.authorization,'Bearer fixture-token');
  res.writeHead(200,{'Content-Type':'application/json'}).end('{"user_id":"fixture"}');
 });
 assert.deepEqual(await coreStartup({url},'fixture-token',url),{online:true});
});
test('a stalled status request still allows saved music after its bounded timeout',async t=>{
 const {url}=await server(t,()=>{});
 assert.deepEqual(await coreStartup({url},'',url,{timeout:30}),{online:false});
});
test('known authentication and configuration errors never open an offline startup as a successful connection',async t=>{
 let status=401;
 const {url}=await server(t,(_req,res)=>res.writeHead(status).end());
 for(status of [401,403,404,302])await assert.rejects(coreStartup({url},'fixture-token',url));
});
test('TLS and unknown failures remain failures rather than weakening the connection policy',async()=>{
 for(const error of [Object.assign(Error('fetch failed'),{cause:{code:'CERT_HAS_EXPIRED'}}),Object.assign(Error('TLS'),{code:'ERR_CERT_AUTHORITY_INVALID'}),Error('invalid configuration')]){
  await assert.rejects(coreStartup({url:'https://music.example'},'fixture-token','https://music.example',{request:async()=>{throw error;}}),error);
 }
});
