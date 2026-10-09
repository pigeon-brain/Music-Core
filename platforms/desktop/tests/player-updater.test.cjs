const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),os=require('node:os');
const {candidate,fileURL}=require('../update-contract.cjs');
const {replaceImage,confirmImage}=require('../appimage-install.cjs');
const {PlayerUpdater}=require('../player-updater.cjs');
const {verifyManifest}=require('../update-signature.cjs');
const row={name:'MusicCore-0.4.2-Setup-x64.exe',bytes:20,sha256:'a'.repeat(64),sha512:Buffer.alloc(64,5).toString('base64')};
const feed=()=>({version:'0.4.2',published:true,notes:[],platforms:['windows'],installers:{windows:{...row}}});
test('installer selection rejects URLs, traversal, downgrade and malformed digests',()=>{
 const valid=candidate(feed(),'windows','0.4.1');assert.equal(fileURL('https://core.example',valid).href,'https://core.example/api/player-updates/files/0.4.2/'+row.name);
 for(const name of ['https://evil.example/update.exe','../update.exe','MusicCore-0.4.1-Setup-x64.exe'])assert.throws(()=>candidate({...feed(),installers:{windows:{...row,name}}},'windows','0.4.1'));
 for(const patch of [{bytes:1_000_000_001},{sha256:'nan'},{sha512:'AAAA'}])assert.throws(()=>candidate({...feed(),installers:{windows:{...row,...patch}}},'windows','0.4.1'));
 assert.throws(()=>candidate(feed(),'windows','0.4.2'));assert.throws(()=>fileURL('http://core.example',valid));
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
  assert.throws(()=>replaceImage(current,path.join(root,'missing'),'0.4.2'));assert.equal(fs.readFileSync(current,'utf8'),'old');
  const backup=replaceImage(current,incoming,'0.4.2');assert.equal(fs.readFileSync(current,'utf8'),'new');assert.equal(fs.readFileSync(backup,'utf8'),'old');
  assert.throws(()=>replaceImage(current,incoming,'0.4.2'));assert.equal(fs.readFileSync(settings,'utf8'),'saved-user-settings');
  confirmImage(current,'0.4.2');assert.equal(fs.existsSync(backup),false);assert.equal(fs.statSync(current).mode&0o777,0o755);
 }finally{fs.rmSync(root,{recursive:true,force:true});}
});
test('old server falls back to page download and oversized metadata is rejected',async()=>{
 const app={isPackaged:false,getVersion:()=> '0.4.1'},connection=()=>({row:{url:'https://core.example'},secret:'synthetic-token'}),calls=[];
 const update=new PlayerUpdater(app,connection,async(url,options)=>{calls.push([String(url),options.headers.get('Authorization'),options.redirect]);return String(url).includes('/api/player-updates/')?new Response('',{status:404}):Response.json(feed());});
 assert.equal((await update.check()).installable,false);assert.equal(calls.length,2);assert.ok(calls.every(row=>row[1]==='Bearer synthetic-token'&&row[2]==='error'));
 await assert.rejects(()=>update.download('0.4.2'));
 const large=new PlayerUpdater(app,connection,async()=>new Response(' '.repeat(16385)));await assert.rejects(()=>large.check());
});
