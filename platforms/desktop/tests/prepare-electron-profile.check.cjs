// A fresh, test-owned profile and synthetic DPAPI credential only.
const {app,safeStorage}=require('electron');
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const directory=path.resolve(process.argv.find(a=>a.startsWith('--profile='))?.slice(10));
const packageDirectory=path.resolve(process.argv.find(a=>a.startsWith('--package='))?.slice(10));
const verify=process.argv.includes('--verify');
let phase='safe-storage',failed=false;
const completion=path.join(directory,verify?'native-credential-verify.json':'native-credential-prepare.json');
function receipt(ok,error){fs.writeFileSync(completion,JSON.stringify({ok,phase,error:error?.name}),{flag:'wx',mode:0o600});}
app.setPath('userData',directory);app.disableHardwareAcceleration();
app.whenReady().then(()=>{
 assert.equal(process.platform,'win32');assert.ok(safeStorage.isEncryptionAvailable());
 const file=path.join(directory,'connections.json'),secret='synthetic-saved-remote-token-123456789';
 if(verify){
  phase='credential-decrypt';
  const data=JSON.parse(fs.readFileSync(file));assert.equal(data.activeId,'saved-local');assert.equal(safeStorage.decryptString(Buffer.from(data.items.find(i=>i.id==='saved-remote').secret,'base64')),secret);
  console.log('PASS original synthetic Windows DPAPI credential remains decryptable');
 }else{
  phase='native-adapter';
  const adapter=require(path.join(packageDirectory,'resources/app/native/taskbar-preview.node'));
  assert.equal(typeof adapter.configure,'function');assert.equal(typeof adapter.restoreToolbar,'function');assert.ok(adapter.toolbarMessage()>0);
  assert.equal(fs.existsSync(file),false);
  phase='encrypted-profile-create';
  fs.writeFileSync(file,JSON.stringify({items:[{id:'saved-local',kind:'local',name:'Synthetic existing local Core',url:''},{id:'saved-remote',kind:'core',name:'Synthetic inactive saved server',url:'https://music.example.invalid',secret:safeStorage.encryptString(secret).toString('base64')}],activeId:'saved-local'}),{flag:'wx',mode:0o600});
  console.log('PASS packaged native Node-API adapter and synthetic saved Windows DPAPI profile');
 }
 receipt(true);
}).catch(error=>{failed=true;receipt(false,error);}).finally(()=>{if(failed)app.exit(1);else app.quit();});
