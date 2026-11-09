const {test}=require('node:test');const assert=require('node:assert/strict');
const fs=require('node:fs');const os=require('node:os');const path=require('node:path');
const {Connections}=require('../connections.cjs');
const {ConnectionRecovery,failure,navigationTimeout}=require('../connection-recovery.cjs');
const vault={isEncryptionAvailable:()=>true,encryptString:s=>Buffer.from('encrypted:'+s),decryptString:b=>b.toString().slice(10)};
function profile(t){
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-restart-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const file=path.join(dir,'connections.json');
 fs.writeFileSync(file,JSON.stringify({items:[{id:'saved',name:'Saved server',kind:'core',url:'https://music.example',secret:vault.encryptString('test-only-token').toString('base64')}],activeId:'saved'}));
 return {file,c:new Connections(dir,vault),before:fs.readFileSync(file,'utf8')};
}
test('cold restart retries a temporary DNS failure without registering or changing saved credentials',async t=>{
 const {file,c,before}=profile(t);let calls=0,recoveryScreens=0;let resolved;
 const recovered=new Promise(resolve=>{resolved=resolve;});
 const r=new ConnectionRecovery({retryDelays:[1],showRecovery:async()=>{recoveryScreens++;},connect:async id=>{
  assert.equal(id,'saved');assert.equal(c.credential(id),'test-only-token');
  if(++calls===1)throw Error('ERR_NAME_NOT_RESOLVED (-105) loading URL');
  resolved();
 }});t.after(()=>r.close());
 assert.equal((await r.select(c.data.activeId)).connected,false);
 assert.equal(r.state.retryScheduled,true);await recovered;
 await r.pending;assert.equal(r.state,null);assert.equal(recoveryScreens,1);
 assert.equal(fs.readFileSync(file,'utf8'),before);assert.equal(new Connections(path.dirname(file),vault).data.activeId,'saved');
});
test('unavailable server exhausts bounded retries and keeps a usable saved selection across restarts',async t=>{
 const {file,c,before}=profile(t);let calls=0,done;const exhausted=new Promise(resolve=>{done=resolve;});
 const r=new ConnectionRecovery({retryDelays:[1],connect:async()=>{calls++;throw Error('ERR_CONNECTION_REFUSED');},showRecovery:async()=>{if(calls===2)done();}});t.after(()=>r.close());
 await r.select(c.data.activeId);await exhausted;await r.pending;
 assert.equal(r.state.phase,'failed');assert.equal(r.state.retryScheduled,false);
 assert.equal(calls,2);assert.equal(fs.readFileSync(file,'utf8'),before);
 assert.equal(new Connections(path.dirname(file),vault).credential(),'test-only-token');
});
test('certificate failure is not bypassed or automatically retried; explicit retry can recover',async t=>{
 let fail=true,calls=0;const r=new ConnectionRecovery({showRecovery:async()=>{},connect:async()=>{calls++;if(fail)throw Error('ERR_CERT_AUTHORITY_INVALID');}});t.after(()=>r.close());
 await r.select('saved');assert.equal(r.state.retryScheduled,false);assert.match(r.state.message,/인증서/);
 fail=false;assert.equal((await r.select('saved')).connected,true);assert.equal(calls,2);assert.equal(r.state,null);
 assert.equal(failure(Error('private token in arbitrary exception')).message.includes('private token'),false);
});
test('launch URL reuses its saved credential instead of saving an empty token over it',async t=>{
 const {file,c,before}=profile(t);
 t.mock.method(global,'fetch',()=>{throw Error('Already saved profiles should not be registered again.');});
 assert.deepEqual(await c.requested('https://music.example/'),{id:'saved'});
 assert.equal(c.credential(),'test-only-token');assert.equal(fs.readFileSync(file,'utf8'),before);
});
test('connection timeout stops navigation and changing configuration cancels automatic retry',async t=>{
 let stopped=0;
 await assert.rejects(navigationTimeout(new Promise(()=>{}),()=>stopped++,1),{code:'ERR_TIMED_OUT'});assert.equal(stopped,1);
 const r=new ConnectionRecovery({connect:async()=>{throw Error('ERR_NETWORK_CHANGED');},showRecovery:async()=>{}});t.after(()=>r.close());
 await r.select('saved');assert.equal(r.state.retryScheduled,true);r.cancelRetry();
 assert.equal(r.state.retryScheduled,false);assert.equal(r.timer,null);
});

test('cancelling while the recovery screen opens prevents the pending timer',async t=>{
 let screenOpened,finishLoading;
 const opening=new Promise(resolve=>{screenOpened=resolve;});
 const loading=new Promise(resolve=>{finishLoading=resolve;});
 const recovery=new ConnectionRecovery({
  connect:async()=>{throw Error('ERR_NETWORK_CHANGED');},
  showRecovery:()=>{screenOpened();return loading;},
 });
 t.after(()=>recovery.close());
 const selection=recovery.select('saved');
 await opening;
 assert.equal(recovery.state.retryScheduled,true);
 recovery.cancelRetry();
 finishLoading();
 await selection;
 assert.equal(recovery.state.retryScheduled,false);
 assert.equal(recovery.timer,null);
});

test('a recovery screen that fails to open clears the planned retry',async t=>{
 const recovery=new ConnectionRecovery({
  connect:async()=>{throw Error('ERR_CONNECTION_REFUSED');},
  showRecovery:async()=>{throw Error('screen failed');},
 });
 t.after(()=>recovery.close());
 await assert.rejects(recovery.select('saved'),/screen failed/);
 assert.equal(recovery.state.retryScheduled,false);
 assert.equal(recovery.timer,null);
});

test('login, permission and Node TLS failures provide safe and distinct instructions',()=>{
 for(const [error,expected] of [
  [Object.assign(Error('private detail'),{status:401}),/로그인 정보/],
  [Object.assign(Error('private detail'),{status:403}),/접근 권한/],
  [new TypeError('private detail',{cause:{code:'CERT_HAS_EXPIRED'}}),/인증서/],
  [new TypeError('private detail',{cause:{code:'ERR_TLS_CERT_ALTNAME_INVALID'}}),/인증서/],
 ]){
  const result=failure(error);
  assert.equal(result.retryable,false);
  assert.match(result.message,expected);
  assert.doesNotMatch(result.message,/private detail/);
 }
});
