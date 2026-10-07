// Real packaged Electron + bundled Go; only an explicitly owned synthetic profile/DB.
const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto'),net=require('node:net');
const {spawn,spawnSync}=require('node:child_process');
let stage='configuration';
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
async function debugPort(){const server=net.createServer();await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const port=server.address().port;await new Promise(resolve=>server.close(resolve));return port;}
async function connect(url){assert.equal(new URL(url).hostname,'127.0.0.1');const socket=new WebSocket(url),pending=new Map();let id=0;
 await new Promise((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('CDP opening timeout')),10000);socket.addEventListener('open',()=>{clearTimeout(timer);resolve();},{once:true});socket.addEventListener('error',()=>{clearTimeout(timer);reject(Error('CDP opening failed'));},{once:true});});
 socket.addEventListener('message',event=>{const value=JSON.parse(event.data),wait=pending.get(value.id);if(!wait)return;pending.delete(value.id);clearTimeout(wait.timer);value.error?wait.reject(Error('CDP command refused')):wait.resolve(value.result);});
 socket.addEventListener('close',()=>{for(const wait of pending.values()){clearTimeout(wait.timer);wait.reject(Error('CDP closed'));}pending.clear();});
 return {send(method,params={}){return new Promise((resolve,reject)=>{const next=++id,timer=setTimeout(()=>{pending.delete(next);reject(Error('CDP response timeout'));},15000);pending.set(next,{resolve,reject,timer});socket.send(JSON.stringify({id:next,method,params}));});},close(){socket.close();}};
}
async function main(){
 assert.equal(process.platform,'win32');const directory=path.resolve(process.env.MUSIC_GO_ELECTRON_TEST_PROFILE),bundle=path.resolve(process.env.MUSIC_GO_ELECTRON_TEST_PACKAGE),dsn=process.env.MUSIC_GO_REMOTE_MEDIA_TEST_DSN;
 const parsed=new URL(dsn);assert.ok(parsed.pathname.startsWith('/musiccore_go_probe_'));assert.ok(['localhost','127.0.0.1'].includes(parsed.hostname));
 const app=path.join(bundle,'MusicCore.exe'),go=path.join(bundle,'resources/app/native/core/MusicCoreGo/music-core-go.exe');
 assert.equal(JSON.parse(fs.readFileSync(path.join(bundle,'resources/app/core-runtime.json'))).runtime,'go');assert.equal(fs.existsSync(path.join(bundle,'resources/app/native/core/MusicCoreLocal')),false);
 const keyFile=path.join(directory,'local-core/core.key'),sqlite=path.join(directory,'local-core/library.db'),connections=path.join(directory,'connections.json'),diagnostic=path.join(directory,'connection-startup.json');
 const key=fs.readFileSync(keyFile),token=key.toString().trim(),original=fs.readFileSync(path.join(directory,'music/합성.wav'));
 const hash=value=>crypto.createHash('sha256').update(value).digest('hex');const sourceHash=hash(fs.readFileSync(sqlite)),saved=fs.readFileSync(connections),snapshot=JSON.parse(fs.readFileSync(path.join(directory,'snapshot/manifest.json')));
 const env={...process.env,MUSIC_DESKTOP_DATABASE_URL:dsn};delete env.MUSIC_DESKTOP_CORE_RUNTIME;delete env.MUSIC_DESKTOP_GO_BINARY;delete env.ELECTRON_RUN_AS_NODE;
 const maintenance={...env,MUSIC_DATABASE_URL:dsn,MUSIC_CORE_TOKEN:token};
 stage='snapshot import';for(const args of [['--initialize-database'],['--import-desktop-snapshot',path.join(directory,'snapshot/transfer.ndjson'),'--desktop-snapshot-sha256',snapshot.snapshot_sha256]]){
  const result=spawnSync(go,args,{env:maintenance,encoding:'utf8',timeout:30000,windowsHide:true});assert.equal(result.status,0);
  if(args[0]==='--import-desktop-snapshot'){const receipt=JSON.parse(result.stdout);assert.equal(receipt.verified,true);fs.writeFileSync(path.join(directory,'local-core/postgres-import.json'),JSON.stringify(receipt),{flag:'wx',mode:0o600});}
 }
 let child,cdp;
 async function start(){const port=await debugPort();child=spawn(app,['--background','--user-data-dir='+directory,'--remote-debugging-port='+port,'--remote-debugging-address=127.0.0.1','--mute-audio'],{env,windowsHide:true,stdio:'ignore'});
  for(let i=0;i<300;i++){
   if(child.exitCode!==null)throw Error('Packaged app exited before readiness');
   try{const status=JSON.parse(fs.readFileSync(diagnostic));if(status.pid===child.pid&&status.phase==='connected'){
    const response=await fetch('http://127.0.0.1:'+port+'/json/list',{signal:AbortSignal.timeout(1000)}),targets=await response.json();const target=targets.find(t=>t.type==='page'&&t.url==='music-core://player/index.html');if(target){cdp=await connect(target.webSocketDebuggerUrl);return;}
   }}catch{}
   await delay(100);
  }
  throw Error('Packaged app/Controller readiness timeout');
 }
 async function evaluate(expression){const result=await cdp.send('Runtime.evaluate',{expression,awaitPromise:true,returnByValue:true,userGesture:true});assert.equal(result.exceptionDetails,undefined);return result.result.value;}
 async function stop(){if(!child)return;const current=child;let timer;const ended=current.exitCode!==null?Promise.resolve():new Promise((resolve,reject)=>{timer=setTimeout(()=>reject(Error('App graceful close timeout')),15000);current.once('exit',code=>{clearTimeout(timer);code===0?resolve():reject(Error('App exit was not graceful'));});});await cdp?.send('Browser.close').catch(()=>{});await ended;cdp?.close();cdp=null;child=null;}
 try{
  stage='packaged app readiness';await start();
  stage='shared React Controller';let rendered=false;for(let i=0;i<30;i++){rendered=await evaluate('Boolean(document.getElementById("root")?.childElementCount)');if(rendered)break;await delay(100);}assert.equal(rendered,true);
  stage='native proxy and saved state';const result=await evaluate(`(async()=>{const status=await fetch('/api/status').then(r=>r.json());const list=await window.MusicCoreHost.request('list');const savedCredential=await window.MusicCoreHost.request('configuration',{id:'saved-remote'});const query=await fetch('/api/catalog/query',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({library_ids:['lib']})}).then(r=>r.json());const preference=await fetch('/api/assets/asset/preferences').then(r=>r.json());return {credentialUsable:savedCredential.hasSecret&&savedCredential.remember,files:status.file_count,active:list.activeId,items:query.items.length,title:query.items[0]?.metadata.title,favorite:preference.favorite,rating:preference.rating};})()`);
  assert.equal(result.credentialUsable,true);assert.equal(result.files,1);assert.equal(result.active,'saved-local');assert.equal(result.items,1);assert.equal(result.title,'눈 🎵');assert.equal(result.favorite,true);assert.equal(result.rating,4.5);
  assert.deepEqual(fs.readFileSync(connections),saved);
  console.log('PASS real packaged Electron main, bundled Go, custom Controller protocol and saved selection/catalog/preferences');
  stage='browser media decode';const playback=await evaluate(`(async()=>{const response=await fetch('/api/assets/asset/playback-ticket',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'});if(!response.ok)throw Error('ticket refused');const ticket=await response.json();const media=await fetch(ticket.url);if(!media.ok)throw Error('media refused');const bytes=await media.arrayBuffer(),digest=Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',bytes))).map(n=>n.toString(16).padStart(2,'0')).join('');const audio=new Audio(ticket.url);audio.muted=true;document.body.appendChild(audio);let played=false;audio.addEventListener('playing',()=>played=true);const ended=new Promise((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('audio timeout')),8000);audio.addEventListener('ended',()=>{clearTimeout(timer);resolve();},{once:true});audio.addEventListener('error',()=>{clearTimeout(timer);reject(Error('audio decode failed'));},{once:true});});await audio.play();await ended;const result={sha256:digest,played,position:audio.currentTime,duration:audio.duration};audio.remove();return result;})()`);
  assert.equal(playback.sha256,hash(original));assert.equal(playback.played,true);assert.ok(playback.duration>=.9&&playback.position>=.9);
  console.log('PASS packaged sandboxed renderer proxy, exact WAV bytes and Chromium audio decode/timeline');
  stage='native output adapter';const output=await evaluate('window.MusicCoreDesktop.snapshot()');assert.equal(typeof output.route,'string');assert.notEqual(output.route_status,'Windows 출력 조회 실패');
  console.log('PASS packaged Windows output helper; physical audio route remains outside this synthetic gate');
  stage='memory sample';const memory=spawnSync(process.env.MUSIC_GO_WINDOWS_PYTHON_TEST||'python',[path.join(__dirname,'windows_memory_probe.py'),'--pid',String(child.pid),'--package-directory',bundle],{encoding:'utf8',timeout:15000,windowsHide:true});assert.equal(memory.status,0);const measured=JSON.parse(memory.stdout);assert.ok(measured.samples.every(s=>s.player.processes>0&&s.core.processes>0));
  stage='graceful close and restart';await stop();await delay(300);await start();const after=await evaluate("fetch('/api/assets/asset/preferences').then(r=>r.json())");assert.equal(after.favorite,true);assert.equal(after.rating,4.5);assert.equal(await evaluate("window.MusicCoreHost.request('configuration',{id:'saved-remote'}).then(c=>c.hasSecret&&c.remember)"),true);assert.deepEqual(fs.readFileSync(connections),saved);assert.deepEqual(fs.readFileSync(keyFile),key);assert.equal(hash(fs.readFileSync(sqlite)),sourceHash);
  console.log('PASS real app graceful close/restart preserves original key, SQLite, selected connection and favorite/rating');
  await stop();
  const report={packaged:true,go_bundled:true,python_core_bundled:false,controller_protocol_verified:true,original_wav_verified:true,chromium_audio_decode_timeline:true,physical_audio_route_verified:false,configuration_bytes_preserved:true,saved_remote_credential_usable:true,sqlite_bytes_preserved:true,core_key_preserved:true,normal_shutdown_restart_verified:true,user_installation_updated:false,memory:measured};
  fs.writeFileSync(process.env.MUSIC_GO_ELECTRON_TEST_REPORT,JSON.stringify(report,null,2));
 }finally{
  cdp?.close();if(child&&child.exitCode===null){child.kill();await new Promise(resolve=>{child.once('exit',resolve);setTimeout(resolve,10000);});}
 }
}
main().catch(error=>{console.error('FAIL packaged Electron Go integration at '+stage+' ('+error.name+')');process.exitCode=1;});
