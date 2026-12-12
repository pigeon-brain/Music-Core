const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),os=require('node:os');
const {candidate,fileURL}=require('../update-contract.cjs');
const imageInstaller=require('../appimage-install.cjs');
const {replaceImage,confirmImage}=imageInstaller;
const {PlayerUpdater}=require('../player-updater.cjs');
const {runVerifiedInstaller}=require('../update-installer-file.cjs');
const {verifyManifest}=require('../update-signature.cjs');
const row={name:'MusicCore-0.4.2-Setup-x64.exe',bytes:20,sha256:'a'.repeat(64),sha512:Buffer.alloc(64,5).toString('base64')};
const feed=()=>({version:'0.4.2',published:true,notes:[],platforms:['windows'],installers:{windows:{...row}}});
test('installer selection rejects URLs, traversal, downgrade and malformed digests',()=>{
 const valid=candidate(feed(),'windows','0.4.1');assert.equal(fileURL('https://core.example',valid).href,'https://core.example/api/player-updates/files/0.4.2/'+row.name);
 const misleading=candidate({...feed(),installers:{windows:{...row,version:'../unrelated'}}},'windows','0.4.1');
 assert.equal(misleading.version,valid.version);assert.equal(fileURL('https://core.example',misleading).href,fileURL('https://core.example',valid).href);
 for(const name of ['https://evil.example/update.exe','../update.exe','MusicCore-0.4.1-Setup-x64.exe'])assert.throws(()=>candidate({...feed(),installers:{windows:{...row,name}}},'windows','0.4.1'));
 for(const patch of [{bytes:1_000_000_001},{sha256:'nan'},{sha512:'AAAA'}])assert.throws(()=>candidate({...feed(),installers:{windows:{...row,...patch}}},'windows','0.4.1'));
 assert.throws(()=>candidate(feed(),'windows','0.4.2'));assert.throws(()=>fileURL('http://core.example',valid));
});
test('the final installer guard never launches a changed Windows installer',t=>{
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-nsis-update-'));
 t.after(()=>fs.rmSync(root,{recursive:true,force:true}));
 const file=path.join(root,'candidate.exe'),original=Buffer.from('MZ synthetic fixture');
 const update={bytes:original.length,sha256:require('node:crypto').createHash('sha256').update(original).digest('hex')};
 let launches=0;
 const install=()=>{launches++;return true;};
 fs.writeFileSync(file,original);
 assert.equal(runVerifiedInstaller(file,update,install),true);
 fs.writeFileSync(file,Buffer.alloc(original.length));
 assert.throws(()=>runVerifiedInstaller(file,update,install),/checksum mismatch/);
 fs.writeFileSync(file,original.subarray(0,-1));
 assert.throws(()=>runVerifiedInstaller(file,update,install),/size mismatch/);
 assert.equal(launches,1);
});
test('manifest signatures reject modified versions, digests, unsigned bytes and other publishers',()=>{
 const crypto=require('node:crypto'),key=crypto.generateKeyPairSync('ed25519'),other=crypto.generateKeyPairSync('ed25519');
 const raw=Buffer.from(JSON.stringify(feed())),sig=crypto.sign(null,raw,key.privateKey).toString('base64');
 verifyManifest(raw,sig,key.publicKey);
 assert.throws(()=>verifyManifest(Buffer.from(JSON.stringify({...feed(),version:'9.0.0'})),sig,key.publicKey));
 assert.throws(()=>verifyManifest(raw,sig,other.publicKey));assert.throws(()=>verifyManifest(raw,null,key.publicKey));
});
test('AppImage replacement preserves settings and old image until confirmed; failures keep executable',{skip:process.platform!=='linux'},()=>{
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-image-update-'));
 try{
  const current=path.join(root,'MusicCore.AppImage'),incoming=path.join(root,'incoming'),settings=path.join(root,'connections.json');
  fs.writeFileSync(current,'old');fs.chmodSync(current,0o755);fs.writeFileSync(incoming,'new');fs.writeFileSync(settings,'saved-user-settings');
  const update={version:'0.4.2',bytes:3,sha256:require('node:crypto').createHash('sha256').update('new').digest('hex')};
  assert.throws(()=>replaceImage(current,path.join(root,'missing'),update));assert.equal(fs.readFileSync(current,'utf8'),'old');
  fs.writeFileSync(incoming,'bad');
  assert.throws(()=>replaceImage(current,incoming,update),/checksum mismatch/);
  fs.writeFileSync(incoming,'n');
  assert.throws(()=>replaceImage(current,incoming,update),/size mismatch/);
  assert.equal(fs.readFileSync(current,'utf8'),'old');
  assert.deepEqual(fs.readdirSync(root).sort(),['MusicCore.AppImage','connections.json','incoming']);
  fs.writeFileSync(incoming,'new');
  const backup=replaceImage(current,incoming,update);assert.equal(fs.readFileSync(current,'utf8'),'new');assert.equal(fs.readFileSync(backup,'utf8'),'old');
  assert.throws(()=>replaceImage(current,incoming,update));assert.equal(fs.readFileSync(settings,'utf8'),'saved-user-settings');
  confirmImage(current,'0.4.2');assert.equal(fs.existsSync(backup),false);assert.equal(fs.statSync(current).mode&0o777,0o755);
 }finally{fs.rmSync(root,{recursive:true,force:true});}
});
test('the AppImage launcher waits for exit and restores an unconfirmed image',{skip:process.platform!=='linux'},async t=>{
 const {spawn}=require('node:child_process'),{once}=require('node:events');
 const {setTimeout:wait}=require('node:timers/promises');
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore image % restart-'));
 t.after(()=>fs.rmSync(root,{recursive:true,force:true}));
 const current=path.join(root,'MusicCore.AppImage'),backup=current+'.musiccore-rollback-0.5.0',journal=path.join(root,'journal');
 const prior='#!/bin/sh\nprintf "old\\n" >> "$1"\n';
 const candidate='#!/bin/sh\nprintf "new\\n" >> "$1"\nexit 23\n';
 fs.writeFileSync(current,candidate,{mode:0o700});fs.writeFileSync(backup,prior,{mode:0o700});
 const parent=spawn(process.execPath,['-e','setInterval(()=>{},10000)'],{stdio:'ignore'});
 t.after(()=>parent.kill());
 await once(parent,'spawn');
 await imageInstaller.launchImage(current,backup,parent.pid,'0.5.0',[journal]);
 await wait(50);assert.equal(fs.existsSync(journal),false);
 parent.kill();await once(parent,'exit');
 for(let i=0;i<60&&(!fs.existsSync(journal)||fs.readFileSync(journal,'utf8')!=='new\nold\n');i++)await wait(100);
 assert.equal(fs.readFileSync(journal,'utf8'),'new\nold\n');
 assert.equal(fs.readFileSync(current,'utf8'),prior);assert.equal(fs.existsSync(backup),false);
});
test('AppImage confirmation timeout restores the old executable while the candidate is alive',{skip:process.platform!=='linux'},async t=>{
 const {spawn}=require('node:child_process'),{once}=require('node:events');
 const {setTimeout:wait}=require('node:timers/promises');
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-image-timeout-'));
 const current=path.join(root,'MusicCore.AppImage'),backup=current+'.musiccore-rollback-0.5.0';
 const started=path.join(root,'started'),oldStarted=path.join(root,'old-started');
 const prior='#!/bin/sh\nprintf "old" > "$2"\n';
 const candidate='#!/bin/sh\nprintf "%s" "$$" > "$1"\nexec /bin/sleep 30\n';
 let candidatePid;
 t.after(()=>{
  if(candidatePid)try{process.kill(candidatePid,'SIGTERM');}catch{}
  fs.rmSync(root,{recursive:true,force:true});
 });
 fs.writeFileSync(current,candidate,{mode:0o700});fs.writeFileSync(backup,prior,{mode:0o700});
 const parent=spawn('/bin/true',{stdio:'ignore'});
 await once(parent,'exit');
 await imageInstaller.launchImage(current,backup,parent.pid,'0.5.0',[started,oldStarted],1);
 for(let i=0;i<80;i++){
  if(!candidatePid&&fs.existsSync(started))candidatePid=Number(fs.readFileSync(started,'utf8'));
  if(candidatePid&&!fs.existsSync(backup))break;
  await wait(50);
 }
 assert.ok(candidatePid);
 assert.doesNotThrow(()=>process.kill(candidatePid,0));
 assert.equal(fs.readFileSync(current,'utf8'),prior);
 assert.equal(fs.existsSync(backup),false);
 assert.equal(fs.existsSync(oldStarted),false);
});
test('a rejected install clears only its updater cache and can be retried',{skip:process.platform!=='linux'},async t=>{
 const root=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-update-retry-'));
 const profile=path.join(root,'profile'),cacheDir=path.join(root,'music-core-desktop-updater');
 const current=path.join(root,'MusicCore.AppImage'),pending=path.join(cacheDir,'pending');
 const update={name:'MusicCore-0.5.1-x64.AppImage',version:'0.5.1',bytes:3,
  sha256:require('node:crypto').createHash('sha256').update('new').digest('hex')};
 const incoming=path.join(pending,update.name),receipt=path.join(profile,'player-update-install.json');
 const settings=path.join(profile,'connections.json'),otherCache=path.join(root,'another-cache');
 const previousImage=process.env.APPIMAGE;
 t.after(()=>{
  if(previousImage===undefined)delete process.env.APPIMAGE;else process.env.APPIMAGE=previousImage;
  fs.rmSync(root,{recursive:true,force:true});
 });
 process.env.APPIMAGE=current;
 fs.mkdirSync(profile);fs.writeFileSync(settings,'saved settings');fs.writeFileSync(otherCache,'unrelated');
 fs.writeFileSync(current,'old');fs.chmodSync(current,0o755);
 let downloads=0,launches=0,quits=0;
 t.mock.method(imageInstaller,'launchImage',async()=>{launches++;});
 class FixtureUpdater extends (require('node:events').EventEmitter){
  downloadedUpdateHelper={cacheDir};
  installerPath=incoming;
  setFeedURL(){}
  async checkForUpdates(){return {updateInfo:{version:update.version}};}
  async downloadUpdate(){
   downloads++;fs.mkdirSync(pending,{recursive:true});fs.writeFileSync(incoming,'new');return [incoming];
  }
 }
 const Module=require('node:module'),load=Module._load;
 t.mock.method(Module,'_load',function(name,...args){
  if(name==='electron-updater')return {AppImageUpdater:FixtureUpdater,NsisUpdater:FixtureUpdater};
  if(name==='electron-updater/out/AppAdapter')return {getAppCacheDir:()=>root};
  return load.call(this,name,...args);
 });
 t.mock.timers.enable({apis:['setTimeout']});
 const app={getPath:()=>profile,getVersion:()=> '0.5.0',commandLine:{getSwitchValue:()=>''},quit:()=>{quits++;}};
 const player=new PlayerUpdater(app);
 player.pending={item:update,row:{url:'https://core.example'},secret:''};
 await player.download(update.version);await player.operation;
 assert.equal(player.snapshot().phase,'ready');
 assert.equal(player.snapshot().version,update.version);
 assert.throws(()=>player.install('0.5.2'),/업데이트를 다시 확인/);
 assert.equal(player.snapshot().phase,'ready');assert.ok(!fs.existsSync(receipt));
 fs.writeFileSync(incoming,'bad');
 assert.equal(player.install(update.version).phase,'installing');
 assert.equal((await player.download(update.version)).phase,'installing');
 assert.equal(downloads,1);assert.ok(fs.existsSync(receipt));
 t.mock.timers.tick(500);
 await new Promise(setImmediate);
 assert.equal(player.snapshot().phase,'error');
 assert.equal(launches,0);assert.equal(quits,0);assert.equal(fs.readFileSync(current,'utf8'),'old');
 assert.ok(!fs.existsSync(cacheDir));assert.ok(!fs.existsSync(receipt));
 assert.equal(fs.readFileSync(settings,'utf8'),'saved settings');
 assert.equal(fs.readFileSync(otherCache,'utf8'),'unrelated');

 await player.download(update.version);await player.operation;
 assert.equal(downloads,2);assert.equal(player.snapshot().phase,'ready');
 player.install();t.mock.timers.tick(500);
 await new Promise(setImmediate);
 assert.equal(launches,1);assert.equal(quits,1);assert.equal(fs.readFileSync(current,'utf8'),'new');
 const {confirmInstall}=require('../update-cleanup.cjs');
 confirmInstall(app);assert.ok(fs.existsSync(receipt));assert.ok(fs.existsSync(incoming));
 confirmInstall({...app,getVersion:()=>update.version});
 assert.ok(!fs.existsSync(cacheDir));assert.ok(!fs.existsSync(receipt));
 assert.equal(fs.readFileSync(settings,'utf8'),'saved settings');
});
test('old server falls back to page download and oversized metadata is rejected',async()=>{
 const app={isPackaged:false,getVersion:()=> '0.4.1'},connection=()=>({row:{url:'https://core.example'},secret:'synthetic-token'}),calls=[];
 const update=new PlayerUpdater(app,connection,async(url,options)=>{calls.push([String(url),options.headers.get('Authorization'),options.redirect]);return String(url).includes('/api/player-updates/')?new Response('',{status:404}):Response.json(feed());});
 assert.equal((await update.check()).installable,false);assert.equal(calls.length,2);assert.ok(calls.every(row=>row[1]==='Bearer synthetic-token'&&row[2]==='error'));
 await assert.rejects(()=>update.download('0.4.2'));
 const large=new PlayerUpdater(app,connection,async()=>new Response(' '.repeat(16385)));await assert.rejects(()=>large.check());
});

test('a failed recheck revokes the previous offer and supersedes an older in-flight check',{skip:process.platform!=='linux'},async t=>{
 const crypto=require('node:crypto'),signatures=require('../update-signature.cjs');
 const {privateKey,publicKey}=crypto.generateKeyPairSync('ed25519');
 t.mock.method(signatures,'verifyManifest',(bytes,signature)=>verifyManifest(bytes,signature,publicKey));
 const previousImage=process.env.APPIMAGE;
 process.env.APPIMAGE='/fixture/MusicCore.AppImage';
 t.after(()=>{
  if(previousImage===undefined)delete process.env.APPIMAGE;else process.env.APPIMAGE=previousImage;
 });
 const version='0.4.2',linux={...row,name:`MusicCore-${version}-x64.AppImage`};
 const bytes=Buffer.from(JSON.stringify({...feed(),installers:{linux}}));
 const signature=crypto.sign(null,bytes,privateKey).toString('base64');
 const response=(signed=true)=>new Response(bytes,{headers:signed?{'X-Music-Core-Update-Signature':signature}:{}});
 let result=response();
 const updater=new PlayerUpdater({isPackaged:true,getVersion:()=> '0.4.1'},
  ()=>({row:{url:'https://core.example'},secret:''}),async()=>result);
 assert.equal((await updater.check()).installable,true);
 result=response(false);
 await assert.rejects(()=>updater.check(),/서명을 확인하지/);
 await assert.rejects(()=>updater.download(version),/먼저 다시 확인/);

 let finishOlder;
 result=new Promise(resolve=>{finishOlder=resolve;});
 const older=assert.rejects(()=>updater.check(),/업데이트 정보를 다시 확인/);
 result=response(false);
 await assert.rejects(()=>updater.check(),/서명을 확인하지/);
 finishOlder(response());
 await older;
 await assert.rejects(()=>updater.download(version),/먼저 다시 확인/);
 result=response();
 assert.equal((await updater.check()).installable,true);
});
