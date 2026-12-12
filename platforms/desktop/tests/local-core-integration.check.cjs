// One real Go child + owned synthetic PostgreSQL. Never use a user database.
const assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {randomUUID}=require('node:crypto');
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
 async function waitForScan(job){
  assert.ok(job.id&&job.library_id&&job.id!==job.library_id);
  for(let i=0;i<200&&(job.status==='queued'||job.status==='running');i++){
   await new Promise(resolve=>setTimeout(resolve,50));
   const result=await request('/api/scans/'+job.id);
   assert.equal(result.status,200);
   job=result.body;
  }
  return job;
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
  const job=await waitForScan(await local.addFolder(music));
  assert.equal(job.status,'complete');
  const library='/api/libraries/'+job.library_id;
  const catalogQuery={library_ids:[job.library_id]};
  const catalog=await request('/api/catalog/query',{method:'POST',body:catalogQuery});
  assert.equal(catalog.status,200);assert.equal(catalog.body.total,1);const asset=catalog.body.items[0].id;
  const ticket=await request('/api/assets/'+asset+'/playback-ticket',{method:'POST',body:{}});
  assert.equal(ticket.status,200);
  const playback=await fetch(address+ticket.body.url,{signal:AbortSignal.timeout(10000)});
  assert.deepEqual(Buffer.from(await playback.arrayBuffer()),wav);
  const favorite=await request('/api/assets/'+asset+'/preferences',{method:'PATCH',body:{expected_version:0,favorite:true,rating:4.5}});
  assert.equal(favorite.status,200);
  const saved=await request('/api/playlists',{method:'POST',body:{name:'Synthetic recovery list',kind:'STATIC',entries:[asset,asset]}});
  assert.equal(saved.status,201);
  async function assertSavedPlaylist(available){
   const result=await request('/api/playlists/'+saved.body.id+'/items');
   assert.equal(result.status,200);
   assert.equal(result.body.version,saved.body.version);
   assert.equal(result.body.total,2);
   assert.deepEqual(result.body.items.map(item=>item.id),[asset,asset]);
   assert.deepEqual(result.body.items.map(item=>item.available),[available,available]);
  }
  await assertSavedPlaylist(true);
  console.log('PASS desktop folder, metadata subprocess, PostgreSQL, original playback and preference');
  let session=(await request('/api/playback/current',{method:'PUT'})).body;
  const player='/api/playback/sessions/'+session.id;
  async function playbackCommand(action,extra){
   const result=await request(player+'/commands',{method:'POST',body:{
    action,command_id:randomUUID(),expected_version:session.version,...extra
   }});
   assert.equal(result.status,200);
   session=result.body.session;
  }
  await playbackCommand('replace',{source:{asset_ids:[asset,asset]},start_index:1,play_when_ready:false});
  await playbackCommand('seek',{position:0.4});
  const outputID=randomUUID();
  async function claim(){
   const result=await request(player+'/output/claim',{method:'POST',body:{
    client_id:outputID,command_id:randomUUID(),expected_version:session.version,label:'Synthetic output',takeover:false
   }});
   assert.equal(result.status,200);
   session=result.body.session;
   return {generation:session.output.generation,lease_token:result.body.lease_token};
  }
  const lease=await claim();
  const occurrenceIDs=session.queue.map(entry=>entry.id);
  assert.equal(occurrenceIDs.length,2);
  assert.notEqual(occurrenceIDs[0],occurrenceIDs[1]);
  const currentOccurrence=occurrenceIDs[1];
  const beforeOutage=session.queue_version;
  function assertQueue(available){
   assert.deepEqual(session.queue.map(entry=>entry.id),occurrenceIDs);
   assert.deepEqual(session.queue.map(entry=>entry.asset_id),[asset,asset]);
   assert.deepEqual(session.queue.map(entry=>entry.track.available),[available,available]);
   assert.equal(session.current_entry_id,currentOccurrence);
   assert.equal(session.position,0.4);
  }
  async function scan(){
   const result=await request(library+'/scans',{method:'POST',body:{}});
   assert.equal(result.status,202);
   return waitForScan(result.body);
  }
  const detached=path.join(directory,'detached');
  fs.renameSync(music,detached);
  assert.equal((await request(library+'/diagnostics')).body.root_status,'unreachable');
  const failed=await scan();
  assert.equal(failed.status,'failed');
  assert.equal(failed.progress.status,'unavailable');
  assert.equal(typeof failed.progress.message,'string');
  assert.ok(failed.progress.message.length>0);
  assert.equal(failed.progress.missing,0);
  assert.equal((await request('/api/assets/'+asset+'/playback-ticket',{method:'POST',body:{}})).status,409);
  const unavailable=(await request('/api/catalog/query',{method:'POST',body:catalogQuery})).body;
  assert.equal(unavailable.total,1);
  assert.equal(unavailable.items[0].id,asset);
  assert.equal(unavailable.items[0].available,false);
  session=(await request(player)).body;
  assertQueue(false);
  await assertSavedPlaylist(false);
  assert.ok(session.queue_version>beforeOutage);
  const outageVersion=session.queue_version;
  fs.mkdirSync(music);
  fs.writeFileSync(path.join(music,'합성.wav'),Buffer.from('different directory'));
  assert.equal((await request(library+'/diagnostics')).body.root_status,'identity_changed');
  assert.equal((await scan()).status,'failed');
  session=(await request(player)).body;
  assertQueue(false);
  assert.equal(session.queue_version,outageVersion);
  console.log('PASS detached folder and different root preserve queue, position and catalog');
  const child=local.child;
  await local.stop();assert.equal(child.exitCode,0);assert.equal(child.signalCode,null);
  local=new LocalCore(directory,options);address=await local.start();
  session=(await request(player)).body;
  assertQueue(false);
  assert.equal(session.output.connected,false);
  await assertSavedPlaylist(false);
  assert.ok(session.output.generation>lease.generation);
  assert.equal((await request(player+'/output/ticket',{method:'POST',body:lease})).status,409);
  fs.rmSync(music,{recursive:true});
  fs.renameSync(detached,music);
  assert.equal((await request(library+'/diagnostics')).body.root_status,'accessible');
  assert.equal((await scan()).status,'complete');
  session=(await request(player)).body;
  assertQueue(true);
  await assertSavedPlaylist(true);
  const recovered=(await request('/api/catalog/query',{method:'POST',body:catalogQuery})).body;
  assert.equal(recovered.total,1);
  assert.equal(recovered.items[0].id,asset);
  const resumed=await request(player+'/output/ticket',{method:'POST',body:await claim()});
  assert.equal(resumed.status,200);
  const recoveredAudio=await fetch(address+resumed.body.url,{signal:AbortSignal.timeout(10000)});
  assert.deepEqual(Buffer.from(await recoveredAudio.arrayBuffer()),wav);
  console.log('PASS restart during outage, original folder return, same entries and original playback');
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
  fs.renameSync(music,detached);
  fs.mkdirSync(music);
  const replacement=path.join(music,'합성.wav');
  const changed=Buffer.from(wav);
  changed[44]=1;
  assert.equal((await scan()).status,'failed');
  const recoveryRoute=library+'/root-recovery';
  assert.equal((await request(recoveryRoute,{method:'POST',body:{},auth:false})).status,401);
  async function recover(body={}){
   const result=await request(recoveryRoute,{method:'POST',body});
   assert.equal(result.status,202);
   return waitForScan(result.body);
  }
  const missing=await recover();
  assert.equal(missing.status,'complete');
  assert.equal(missing.progress.eligible,false);
  assert.equal(missing.progress.missing,1);
  fs.writeFileSync(replacement,changed);
  const mismatched=await recover();
  assert.equal(mismatched.status,'complete');
  assert.equal(mismatched.progress.eligible,false);
  assert.equal(mismatched.progress.mismatched,1);
  assert.equal((await recover({verification_id:mismatched.id})).status,'failed');
  fs.writeFileSync(replacement,wav);
  const fixtureTime=new Date('2020-01-01T00:00:00Z');
  fs.utimesSync(replacement,fixtureTime,fixtureTime);
  const verified=await recover();
  assert.equal(verified.status,'complete');
  assert.equal(verified.progress.eligible,true);
  assert.equal(verified.progress.matched,1);
  fs.writeFileSync(replacement,changed);
  fs.utimesSync(replacement,fixtureTime,fixtureTime);
  const stale=await recover({verification_id:verified.id});
  assert.equal(stale.status,'failed');
  assert.ok(stale.progress.message);
  assert.equal((await request(library+'/diagnostics')).body.root_status,'identity_changed');
  fs.writeFileSync(replacement,wav);
  const again=await recover();
  const applied=await recover({verification_id:again.id});
  assert.equal(applied.status,'complete');
  assert.equal(applied.progress.applied,true);
  assert.equal((await request(library+'/diagnostics')).body.root_status,'accessible');
  session=(await request(player)).body;
  assertQueue(false);
  const replacementScan=await scan();
  assert.equal(replacementScan.status,'complete');
  assert.equal(replacementScan.progress.unchanged,1);
  session=(await request(player)).body;
  assertQueue(true);
  assert.equal((await request('/api/assets/'+asset+'/preferences')).body.favorite,true);
  const replacementTicket=await request('/api/assets/'+asset+'/playback-ticket',{method:'POST',body:{}});
  assert.equal(replacementTicket.status,200);
  const replacementAudio=await fetch(address+replacementTicket.body.url,{signal:AbortSignal.timeout(10000)});
  assert.deepEqual(Buffer.from(await replacementAudio.arrayBuffer()),wav);
  console.log('PASS replacement folder requires exact content and fresh verification, preserves queue and original playback');
 }finally{await local.stop();fs.rmSync(directory,{recursive:true,force:true});}
}
main().catch(error=>{
 const location=/local-core-integration\.check\.cjs:(\d+)/.exec(error.stack||'');
 console.error('FAIL Go desktop integration (synthetic fixture)'+(location?' at line '+location[1]:''));
 process.exitCode=1;
});
