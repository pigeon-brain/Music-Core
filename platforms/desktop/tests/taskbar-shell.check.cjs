// Run with the project's Electron, in a disposable profile. No real playback,
// saved server credentials or Explorer restart is involved.
const {app,BrowserWindow,nativeImage}=require('electron');
const {TaskbarPlayer}=require('../taskbar-player.cjs');
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const root=path.resolve(__dirname,'../../..'),profile=path.join(root,'.local','taskbar-shell-'+process.pid);
app.setPath('userData',profile);app.disableHardwareAcceleration();
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
let window,player;
app.whenReady().then(async()=>{
  window=new BrowserWindow({show:false,width:450,height:540,title:'Music Core taskbar verification',webPreferences:{sandbox:true}});
  const calls=[],commands=[];let restored=0,created=0;
  const register=window.setThumbarButtons.bind(window);
  window.setThumbarButtons=buttons=>{const accepted=register(buttons);calls.push({accepted,count:buttons.length,emptyIcons:buttons.some(b=>b.icon.isEmpty())});return accepted;};
  window.webContents.send=(channel,command)=>{if(channel==='music-core-taskbar-command')commands.push(command);};
  player=new TaskbarPlayer(window,nativeImage);
  const restore=player.adapter.restoreToolbar;
  player.adapter.restoreToolbar=handle=>{restored++;return restore(handle);};
  const shell=player.shellCreated.bind(player);player.shellCreated=()=>{created++;shell();};
  assert(window.isWindowMessageHooked(player.adapter.toolbarMessage()));
  player.update({title:'Fixture',artist:'Fixture artist',key:'test',playing:true,enabled:true});
  await window.loadURL('data:text/html,<title>Music Core taskbar verification</title>');
  window.showInactive();await delay(600);
  assert(created>=1,'Windows did not deliver TaskbarButtonCreated');
  assert(restored>=1);assert(player.buttonsAvailable);
  const handle=window.getNativeWindowHandle();const hwnd=handle.length===8?handle.readBigUInt64LE():BigInt(handle.readUInt32LE());
  const python=path.join(root,'.venv','Scripts','python.exe');
  // Send asynchronously: SendMessage waits for Electron's message loop, which
  // must stay free while this helper runs.
  function click(index){return new Promise((resolve,reject)=>require('node:child_process').execFile(python,['-c',
    'import ctypes,sys;u=ctypes.windll.user32;u.PostMessageW.argtypes=[ctypes.c_void_p,ctypes.c_uint,ctypes.c_size_t,ctypes.c_ssize_t];assert u.PostMessageW(int(sys.argv[1]),0x111,int(sys.argv[2]),0)',String(hwnd),String((0x1800<<16)|(40001+index))],{windowsHide:true},error=>error?reject(error):resolve()));}
  for(const index of [0,1,2]){await click(index);await delay(50);}
  assert.deepEqual(commands,['previous','pause','next']);
  player.update({title:'Paused',key:'test',playing:false,enabled:true});
  window.hide();await delay(100);window.showInactive();await delay(600);
  assert(player.buttonsAvailable);await click(1);await delay(50);assert.equal(commands.at(-1),'play');
  window.minimize();await delay(100);window.restore();await delay(200);assert(player.buttonsAvailable);
  await window.reload();await delay(200);assert(player.buttonsAvailable);
  assert(calls.every(c=>c.count===3&&!c.emptyIcons));
  const report={electron:process.versions.electron,shellCreatedMessages:created,nativeRestoreCalls:restored,registrationCalls:calls.length,allRegistrationsAccepted:calls.every(c=>c.accepted),buttonCount:3,commands,showHideRestoreReload:true,actualExplorerHoverVisual:'not verified',isolatedProfile:true};
  fs.writeFileSync(path.join(root,'output/taskbar-shell-0.3.103.json'),JSON.stringify(report,null,2));console.log(JSON.stringify(report));
}).catch(error=>{console.error(error.stack);process.exitCode=1;}).finally(()=>{player?.dispose();window?.destroy();app.quit();});
// The external runner removes this profile after Electron exits. Its storage
// files are still locked while app's quit event is being emitted on Windows.
