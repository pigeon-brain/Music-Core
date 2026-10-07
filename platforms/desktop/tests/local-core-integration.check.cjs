// One real Go child + owned synthetic PostgreSQL. Never use a user database.
const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {LocalCore}=require('../local-core.cjs');
async function main(){
 const databaseURL=process.env.MUSIC_GO_REMOTE_MEDIA_TEST_DSN;
 const parsed=new URL(databaseURL);
 assert.ok(parsed.pathname.startsWith('/musiccore_go_probe_'));
 assert.ok(['127.0.0.1','localhost',''].includes(parsed.hostname));
 if(!parsed.hostname)assert.ok(path.isAbsolute(parsed.searchParams.get('host')||''));
 const directory=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-go-desktop-'));
 const music=path.join(directory,'음악 🎵');fs.mkdirSync(music);
 const wav=Buffer.alloc(44+44100*4);wav.write('RIFF');wav.writeUInt32LE(wav.length-8,4);wav.write('WAVEfmt ',8);wav.writeUInt32LE(16,16);wav.writeUInt16LE(1,20);wav.writeUInt16LE(2,22);wav.writeUInt32LE(44100,24);wav.writeUInt32LE(176400,28);wav.writeUInt16LE(4,32);wav.writeUInt16LE(16,34);wav.write('data',36);wav.writeUInt32LE(wav.length-44,40);
 fs.writeFileSync(path.join(music,'합성.wav'),wav);
 const options={runtime:'go',executable:process.env.MUSIC_GO_DESKTOP_TEST_BINARY,databaseURL,controllerDirectory:process.env.MUSIC_GO_DESKTOP_TEST_CONTROLLER,ffmpeg:process.env.MUSIC_GO_TRANSCODE_TEST_FFMPEG||'ffmpeg'};
 let local=new LocalCore(directory,options),address;
 fs.mkdirSync(local.directory);const existingToken='synthetic-existing-desktop-key-123456789';
 fs.writeFileSync(path.join(local.directory,'core.key'),existingToken,{mode:0o600});
 async function request(route,{method='GET',body,auth=true}={}){
  const response=await fetch(address+route,{method,headers:{...(auth?{Authorization:'Bearer '+existingToken}:{}),...(body?{'Content-Type':'application/json'}:{})},...(body?{body:JSON.stringify(body)}:{}),signal:AbortSignal.timeout(10000)});
  return {status:response.status,body:await response.json()};
 }
 try{
  const first=local.start();assert.equal(local.start(),first);address=await first;
  assert.ok(/^http:\/\/127\.0\.0\.1:\d+$/.test(address));assert.equal(local.token,existingToken);
  let proxy;
  require('../player-protocol.cjs').install({registerFileProtocol:()=>{},handle:(_scheme,handler)=>{proxy=handler;}},{fetch},directory,
   ()=>({item:{kind:'local',url:''},origin:address,secret:local.token}));
  assert.equal((await proxy(new Request('music-core://player/api/status',{headers:{Authorization:'Bearer renderer-override'}}))).status,200);
  for(const route of ['/api/desktop/allow-folder','/api/%64esktop/allow-folder','/api/desktop%2Fallow-folder']){
   assert.equal((await proxy(new Request('music-core://player'+route,{method:'POST',body:JSON.stringify({path:music})}))).status,403);
  }
  assert.equal((await request('/api/desktop/allow-folder',{method:'POST',body:{path:music},auth:false})).status,403);
  assert.equal((await request('/api/libraries',{method:'POST',body:{name:'Synthetic desktop',path:music}})).status,403);
  console.log('PASS Go desktop readiness, existing token, native API proxy and explicit folder admission');
  const library=await local.addFolder(music);let catalog;
  for(let i=0;i<200;i++){
   catalog=await request('/api/catalog/query',{method:'POST',body:{library_ids:[library.id]}});
   if(catalog.status===200&&catalog.body.total===1)break;
   await new Promise(resolve=>setTimeout(resolve,50));
  }
  assert.equal(catalog.status,200);assert.equal(catalog.body.total,1);const asset=catalog.body.items[0].id;
  const ticket=await request('/api/assets/'+asset+'/playback-ticket',{method:'POST',body:{}});
  assert.equal(ticket.status,200);
  const playback=await fetch(address+ticket.body.url,{signal:AbortSignal.timeout(10000)});
  assert.deepEqual(Buffer.from(await playback.arrayBuffer()),wav);
  const favorite=await request('/api/assets/'+asset+'/preferences',{method:'PATCH',body:{expected_version:0,favorite:true,rating:4.5}});
  assert.equal(favorite.status,200);
  console.log('PASS desktop folder, metadata subprocess, PostgreSQL, original playback and preference');
  const child=local.child;
  await local.stop();assert.equal(child.exitCode,0);assert.equal(child.signalCode,null);
  local=new LocalCore(directory,options);address=await local.start();
  assert.equal((await request('/api/assets/'+asset+'/preferences')).body.favorite,true);
  assert.equal((await request('/api/desktop/allow-folder',{method:'POST',body:{path:music},auth:false})).status,403);
  assert.ok(local.token===existingToken);
  // Existing library grant is restored; overlap is detected rather than a 403.
  assert.equal((await request('/api/libraries',{method:'POST',body:{name:'Duplicate',path:music}})).status,409);
  console.log('PASS stdin EOF graceful shutdown, DB ownership reacquisition and saved library/token/preference');
  const owner=local.child;
  const stopping=local.stop();const restarting=local.start();await stopping;address=await restarting;
  assert.equal(owner.exitCode,0);assert.notEqual(local.child.pid,owner.pid);
  assert.equal((await request('/api/assets/'+asset+'/preferences')).body.rating,4.5);
  console.log('PASS immediate stop/start serializes child ownership without losing preference');
 }finally{await local.stop();fs.rmSync(directory,{recursive:true,force:true});}
}
main().catch(()=>{console.error('FAIL Go desktop integration (synthetic fixture)');process.exitCode=1;});
