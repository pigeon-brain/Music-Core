const {app,BrowserWindow,ipcMain,session,Menu,dialog,safeStorage,screen,shell,clipboard,nativeImage,ClipboardItem,protocol,net,powerSaveBlocker}=require('electron');
// AppImage's legacy launcher can add this switch when its namespace probe fails.
if(process.platform==='linux'&&app.commandLine.hasSwitch('no-sandbox')){
  dialog.showErrorBox('Music Core','Chromium 샌드박스가 꺼져 있어 실행을 중단했습니다. Linux에서 샌드박스를 사용할 수 있는지 확인하세요.');
  app.exit(1);
  return;
}
const {ScreenAwake}=require('./screen-awake.cjs');
const {install:installPlayerProtocol,playerURL}=require('./player-protocol.cjs');
const subsonic=require('./subsonic-client.cjs');
const sources=require('./source-client.cjs');
const {LocalFiles}=require('./local-files.cjs');
const {DirectMedia}=require('./direct-media.cjs');
// A 2D music UI does not need the Windows GPU driver's large private pools.
// Keep Chromium sandboxing and native audio; --hardware-ui permits diagnostics
// or machines whose scrolling performs better with hardware composition.
if(process.platform==='win32'&&!app.commandLine.hasSwitch('hardware-ui'))app.disableHardwareAcceleration();
protocol.registerSchemesAsPrivileged(['music-core','music-core-file'].map(scheme=>({scheme,privileges:{standard:true,secure:true,supportFetchAPI:true,stream:true,corsEnabled:true}})));
const {FileActions}=require('./file-actions.cjs');
const {PlayerWindow}=require('./player-window.cjs');
const {TaskbarPlayer}=require('./taskbar-player.cjs');
const path=require('node:path');const {pathToFileURL}=require('node:url');
const {probe,unknown,publicOutput,privateGainOutput}=require('./outputs.cjs');
const {Connections,origin}=require('./connections.cjs');const {LocalCore}=require('./local-core.cjs');
const musicbeeHistory=require('./musicbee-history.cjs');
const {ConnectionRecovery,failure,navigationTimeout}=require('./connection-recovery.cjs');
const {StartupDiagnostics,savedSetupSelection,reopenedSetupSelection}=require('./startup-diagnostics.cjs');
let profileError;
try{require('./profile.cjs').configureProfile(app);}catch{profileError=Error('저장된 연결 설정의 접근 권한을 확인하세요. 설정 파일을 지우거나 저장소를 다시 등록하지 마세요.');}
const requested=process.argv.find(v=>v.startsWith('--core-url='))?.slice(11);
if(!app.requestSingleInstanceLock())app.quit();
else {
  let window,connections,local,localFiles,directMedia,coreMedia,recovery,core=null,cache={...unknown('출력 정보 확인 중')},at=0,pending;
  function outputSnapshot(){
    if(Date.now()-at<5000)return cache;
    if(!pending){
      const request=probe(process.platform,[...new Set([process.pid,...app.getAppMetrics().map(p=>p.pid)])])
        .catch(()=>unknown(process.platform==='linux'?'출력 조회 실패 · pw-dump/pactl과 사용자 오디오 세션을 확인하세요.':'Windows 출력 조회 실패'))
        .then(result=>{if(pending===request){cache=result;at=Date.now();pending=null;}return cache;});
      pending=request;
    }
    return pending;
  }
  let startupLog;
  const credential=(id=connections.data.activeId)=>connections.get(id).kind==='local'?local.token:connections.credential(id);
  const logStartup=(phase,extra={})=>{if(!startupLog)return;let state={};try{const data=connections?.data;if(data)state={source:connections.settings.source,connections:data.items.length,selected:!!data.activeId};}catch{state={code:'SETTINGS_UNREADABLE'};}
    startupLog.record({phase,...state,...extra});};
  // Use the same escaped file URL for navigation and the trusted renderer check.
  const setupURL=pathToFileURL(path.join(__dirname,'controller/connect.html')).href;
  function confirmInstall(){
    try{
      require('./appimage-install.cjs').confirmImage(process.env.APPIMAGE,app.getVersion());
      require('./update-cleanup.cjs').confirmInstall(app);
    }catch{logStartup('update-cleanup-pending');}
  }
  const allowed=url=>{try{return url===setupURL || new URL(url).protocol==='music-core:'&&new URL(url).hostname==='player';}catch{return false;}};
  const trusted=event=>{if(event.sender!==window.webContents||event.senderFrame!==window.webContents.mainFrame||!allowed(event.senderFrame.url))throw Error('허용되지 않은 앱 요청');};
  async function select(id){
    const item=connections.hydrated(id);
    if(item.kind!=='local')connections.credential(id);
    const destination=item.kind==='files'?'files://local':item.kind==='local'?await local.start():item.kind==='subsonic'||sources.kinds.has(item.kind)?item.url:origin(item.url);
    if(item.kind==='files'){await localFiles.root(item);localFiles.start(item);}
    else if(item.kind==='subsonic'){try{await subsonic.jsonRequest(item,connections.credential(id),'ping',{},3000);}catch{logStartup('offline-player');}}
    else if(sources.kinds.has(item.kind)){/* Direct providers load cached libraries and report network state in the Controller. */}
    else {const startup=await require('./core-startup.cjs').coreStartup(item,credential(id),destination);if(!startup.online)logStartup('offline-player');}
    connections.select(id);core=destination;cache={...unknown('출력 정보 확인 중')};at=0;pending=null;
    logStartup('connecting');
    if(item.kind==='core')try{await require('./legacy-storage.cjs').migrate({BrowserWindow,session:session.defaultSession,window,origin:destination,id:item.id,directory:app.getPath('userData')});}catch{logStartup('preferences-migration-pending');}
    await navigationTimeout(window.loadURL(playerURL),()=>window.webContents.stop());
    if(window.webContents.getURL()!==playerURL)throw Object.assign(Error('ERR_ABORTED'),{code:'ERR_ABORTED'});
    logStartup('connected');
    confirmInstall();
    if(item.kind!=='local')local.stop();
  }
  app.on('second-instance',()=>{
    window?.show();window?.focus();
    logStartup('reopened',{screen:window?.webContents.getURL()===setupURL?'setup':'controller'});
    // Launching the saved shortcut is an explicit retry, including a window
    // left on the recovery screen after the automatic retries were exhausted.
    if(!window||!connections||!recovery)return;
    try{const id=reopenedSetupSelection(window.webContents.getURL(),setupURL,connections.data,recovery);
      if(id)void recovery.select(id).catch(error=>{logStartup('reopen-error',{code:String(error?.code||'CONNECTION_REOPEN_ERROR').match(/^[A-Z_]+$/)?.[0]||'CONNECTION_REOPEN_ERROR'});});
    }catch{logStartup('reopen-error',{code:'SETTINGS_UNREADABLE'});}
  });
  app.on('before-quit',()=>{recovery?.close();local?.stop();});
  app.whenReady().then(async()=>{
    startupLog=new StartupDiagnostics(app.getPath('userData'),{version:app.getVersion(),packaged:app.isPackaged,
      profile:path.basename(app.getPath('userData')),pid:process.pid,parentPid:process.ppid});logStartup('profile-ready');
    if(process.env.APPIMAGE&&/^\d+\.\d+\.\d+$/.test(process.env.MUSICCORE_APPIMAGE_ROLLBACK_VERSION||'')){
      const failedVersion=process.env.MUSICCORE_APPIMAGE_ROLLBACK_VERSION;
      delete process.env.MUSICCORE_APPIMAGE_ROLLBACK_VERSION;
      logStartup('appimage-rollback');
      try{require('./update-cleanup.cjs').clearRecordedInstall(app,failedVersion);}
      catch{logStartup('update-cleanup-pending');}
    }
    if(profileError)throw profileError;
    app.setAppUserModelId('org.musiccore.desktop');
    connections=new Connections(app.getPath('userData'),safeStorage);local=new LocalCore(app.getPath('userData'),require('./local-core-config.cjs').options());
    localFiles=new LocalFiles(app.getPath('userData'));
    directMedia=new DirectMedia(app.getPath('userData'));
    coreMedia=new (require('./core-media.cjs').CoreMedia)(app.getPath('userData'));
    installPlayerProtocol(protocol,net,path.join(__dirname,'controller'),()=>{
      const item=connections.data.items.find(i=>i.id===connections.data.activeId);
      return item&&core?{item:connections.hydrated(item.id),origin:core,secret:credential(item.id),files:localFiles,media:directMedia,coreMedia,nativeImage}:null;
    });
    logStartup('loaded');
    session.defaultSession.setPermissionRequestHandler((_web,_permission,callback)=>callback(false));
    session.defaultSession.setPermissionCheckHandler(()=>false);
    window=new BrowserWindow({show:!app.commandLine.hasSwitch('background'),width:1250,height:850,minWidth:450,minHeight:540,title:'Music Core',autoHideMenuBar:true,
      webPreferences:{preload:path.join(__dirname,'preload.cjs'),nodeIntegration:false,contextIsolation:true,sandbox:true,backgroundThrottling:false}});
    Menu.setApplicationMenu(null);window.removeMenu();window.setMenuBarVisibility(false);
    // Audio lease/watchdog timers must keep running, but hidden UI work need not.
    const publishVisibility=()=>{if(!window.isDestroyed())window.webContents.send('music-core-visibility',window.isVisible()&&!window.isMinimized());};
    for(const event of ['show','hide','minimize','restore'])window.on(event,publishVisibility);
    recovery=new ConnectionRecovery({connect:select,showRecovery:async()=>{core=null;logStartup('connection-failed');await window.loadURL(setupURL);}});
    window.webContents.on('did-finish-load',()=>{
      publishVisibility();
      const url=window.webContents.getURL(),setup=url===setupURL;
      logStartup('screen-loaded',{screen:setup?'setup':'controller'});
      // Returning through browser history must not trap a configured installation
      // on the registration page. Network-failure recovery retains its own state.
      if(setup){
        if(process.env.APPIMAGE)confirmInstall();
        const id=savedSetupSelection(url,setupURL,connections.data,recovery);if(id)void recovery.select(id);
      }
    });
    const playerWindow=new PlayerWindow(window,screen);
    const screenAwake=new ScreenAwake(window,powerSaveBlocker);
    const taskbarPlayer=new TaskbarPlayer(window,nativeImage);
    ipcMain.handle('music-core-taskbar-update',(event,value)=>{trusted(event);return taskbarPlayer.update(value);});
    ipcMain.handle('music-core-taskbar-reset',event=>{trusted(event);taskbarPlayer.reset();});
    ipcMain.on('music-core-taskbar-bitmap',(event,id,pixels)=>{try{trusted(event);taskbarPlayer.respond(id,pixels);}catch{/* Ignore stale/untrusted preview data. */}});
    const files=new FileActions(app.getPath('userData'),{dialog,shell,clipboard,nativeImage,ClipboardItem},window);
    const updates=new (require('./player-updater.cjs').PlayerUpdater)(app,()=>{
      const rows=connections.data.items,item=rows.find(p=>p.id===connections.data.activeId&&p.kind==='core')||rows.find(p=>p.kind==='core');
      if(!item)throw Error('업데이트 정보를 제공하는 저장된 Music Core 연결이 없습니다.');
      return {row:connections.hydrated(item.id),secret:connections.credential(item.id)};
    },net.fetch.bind(net));
    ipcMain.handle('music-core-player-window',(event,value)=>{trusted(event);return playerWindow.set(value);});
    // Reload, server changes and renderer recovery all start at the normal window size.
    window.webContents.on('did-start-navigation',(_event,_url,inPlace,mainFrame)=>{if(mainFrame&&!inPlace){playerWindow.set({mode:'full'});taskbarPlayer.reset();}});
    window.webContents.on('before-input-event',(event,input)=>{
      if(input.type!=='keyDown')return;
      if(input.key==='F5'||(input.control||input.meta)&&input.key.toLowerCase()==='r'){event.preventDefault();window.webContents.reloadIgnoringCache();}
      if(input.key==='F11'){event.preventDefault();window.setFullScreen(!window.isFullScreen());}
      if(input.control||input.meta){const key=input.key;if(['0','+','=','-'].includes(key)){event.preventDefault();window.webContents.setZoomLevel(key==='0'?0:window.webContents.getZoomLevel()+(key==='-'?-0.5:0.5));}}
    });
    window.webContents.setWindowOpenHandler(()=>({action:'deny'}));
    window.webContents.on('will-navigate',(event,url)=>{if(!allowed(url))event.preventDefault();});
    window.webContents.on('will-redirect',(event,url)=>{if(!allowed(url))event.preventDefault();});
    window.webContents.on('will-attach-webview',event=>event.preventDefault());
    ipcMain.handle('music-core-connections',async(event,action,body={})=>{
      trusted(event);
      if(action==='gain-output')return privateGainOutput(await outputSnapshot());
      if(action==='screen-awake')return screenAwake.set(body.active);
      if(action==='player-updates')return updates.check();
      if(action==='player-update-state')return updates.snapshot();
      if(action==='player-update-download')return updates.download(body.version);
      if(action==='player-update-install')return updates.install(body.version);
      if(action==='open-external'){
        if(typeof body.url!=='string'||body.url.length>2048)throw Error('링크 주소를 확인하세요.');
        const url=new URL(body.url);if(url.protocol!=='https:'||url.username||url.password)throw Error('HTTPS 링크만 열 수 있습니다.');
        await shell.openExternal(url.href);return {opened:true};
      }
      if(action==='list'){
        const state=connections.list(local.available());
        // Re-read the durable store. A recovered profile must not remain trapped
        // in an empty first-run screen until the application is restarted.
        const id=savedSetupSelection(window.webContents.getURL(),setupURL,state,recovery);
        if(id){logStartup('saved-setup-recovery');void recovery.select(id);}
        return {...state,startup:recovery.state};
      }
      if(action==='file-reveal'||action==='file-mapping'){const item=connections.get(connections.data.activeId);if(item.kind==='files'){const file=await localFiles.file(item,body.asset_id||body.id);return files.openLocated(file);}return files.reveal(core,body,item.kind==='local',action==='file-mapping');}
      if(action==='image-copy'||action==='image-save')return files.image(action==='image-copy'?'copy':'save',body);
      if(action==='copy-text'){
        if(typeof body.text!=='string'||body.text.length>2000)throw Error('공유할 곡 정보를 확인하세요.');
        await clipboard.write([new ClipboardItem({'text/plain':new Blob([body.text],{type:'text/plain'})})]);return {copied:true};
      }
      if(action==='share-file'){
        const item=connections.hydrated(connections.data.activeId),secret=credential(),destination=core;
        return files.share(body,async()=>{
          const signal=AbortSignal.timeout(90000);
          if(item.kind==='files')return net.fetch(pathToFileURL(await localFiles.file(item,body.id)).href,{signal});
          if(sources.kinds.has(item.kind))return sources.media(item,secret,body.spec||sources.downloadDescriptor(item,body.id),{signal,fetcher:net.fetch.bind(net)});
          const url=item.kind==='subsonic'?subsonic.requestURL(item,secret,'download',{id:body.id}):destination+'/api/assets/'+encodeURIComponent(body.id)+'/stream';
          return require('./connection-http.cjs').request(item,secret,url,{signal,redirect:'error',headers:item.kind==='subsonic'?{}:{Authorization:'Bearer '+secret}},net.fetch.bind(net));
        });
      }
      if(action==='musicbee-status')return {supported:process.platform==='win32'};
      if(action==='musicbee-read'){if(process.platform!=='win32')throw Error('MusicBee 직접 읽기는 Windows에서 지원합니다.');return musicbeeHistory.read();}
      if(action==='musicbee-install'){if(process.platform!=='win32')throw Error('MusicBee 도우미는 Windows용입니다.');return musicbeeHistory.install(app.getPath('appData'));}
      if(action==='context'){const current=connections.data.items.find(p=>p.id===connections.data.activeId);return current?{id:current.id,name:current.name,kind:current.kind,url:current.url,username:current.username,auth:current.auth,source:current.source}:null;}
      if(action==='source-request'||action==='subsonic-request'){
        try{
          const item=connections.hydrated(connections.data.activeId),secret=connections.credential(item.id);
          if(action==='source-request')return {result:await sources.request(item,secret,body)};
          if(item.kind!=='subsonic')throw Error('OpenSubsonic 직접 연결을 선택하세요.');
          if(body.connection_id&&body.connection_id!==item.id)throw Object.assign(Error('음악 소스 연결이 변경됐습니다.'),{status:409});
          const result=await subsonic.jsonRequest(item,secret,body.endpoint,body.params);
          if(connections.data.activeId!==item.id)throw Object.assign(Error('음악 소스 연결이 변경됐습니다.'),{status:409});
          return {result};
        }catch(error){
          // Electron strips custom Error fields across IPC. Return the HTTP
          // status separately so an authentication error cannot use stale data.
          const status=Number.isInteger(error?.status)?error.status:undefined;
          return {error:failure(error).message,status};
        }
      }
      if(action==='files-request'){
        const item=connections.get(connections.data.activeId);
        if(item.kind!=='files')throw Error('로컬 음악 폴더를 선택하세요.');
        if(body.connection_id!==item.id)throw Error('음악 소스 연결이 변경됐습니다.');
        const result=await localFiles.request(item,body.endpoint,body.params);
        if(connections.data.activeId!==item.id)throw Error('음악 소스 연결이 변경됐습니다.');
        return result;
      }
      if(action==='media-ticket'){
        const id=connections.data.activeId;
        if(body.connection_id&&body.connection_id!==id)throw Error('소스 연결이 변경됐습니다.');
        return {url:await directMedia.ticket(id,body.id,body.expected_bytes)};
      }
      if(action==='core-media-ticket'){
        const item=connections.hydrated(connections.data.activeId);
        if(body.connection_id&&body.connection_id!==item.id)throw Error('소스 연결이 변경됐습니다.');
        return {url:await coreMedia.ticket({...item,url:core},credential(),body.sha256,body.bytes,body.repairable===true)};
      }
      if(action==='core-media-download'){const item=connections.hydrated(connections.data.activeId);if(body.connection_id&&body.connection_id!==item.id)throw Error('소스 연결이 변경됐습니다.');return coreMedia.download({...item,url:core},credential(),body.spec,body.max_bytes,net);}
      if(action==='core-media-trim'){
        const item=connections.hydrated(connections.data.activeId);
        if(body.connection_id&&body.connection_id!==item.id)throw Error('소스 연결이 변경됐습니다.');
        await coreMedia.trim({...item,url:core},credential(),body.retained);return {trimmed:true};
      }
      if(action==='core-media-prune'){
        const item=connections.hydrated(connections.data.activeId);
        if(body.connection_id!==item.id)throw Error('소스 연결이 변경됐습니다.');
        return {removed:await coreMedia.prune({...item,url:core},credential(),body.ids)};
      }
      if(action==='media-download'){
        const item=connections.hydrated(connections.data.activeId);
        if(body.connection_id&&body.connection_id!==item.id)throw Error('소스 연결이 변경됐습니다.');
        return directMedia.download(item,connections.credential(),body.id,body.max_bytes,net,body.spec,
          {cacheKey:body.cache_key,expectedBytes:body.expected_bytes});
      }
      if(action==='media-trim'){
        const id=connections.data.activeId;
        if(body.connection_id&&body.connection_id!==id)throw Error('소스 연결이 변경됐습니다.');
        await directMedia.trim(id,body.retained);return {trimmed:true};
      }
      if(action==='media-prune'){
        const id=connections.data.activeId;
        if(body.connection_id!==id)throw Error('소스 연결이 변경됐습니다.');
        return {removed:await directMedia.prune(id,body.ids)};
      }
      if(action==='files-add'){const chosen=await dialog.showOpenDialog(window,{title:'플레이어에서 사용할 음악 폴더',properties:['openDirectory']});if(chosen.canceled)return {cancelled:true};const item=await connections.folder(chosen.filePaths[0]);return recovery.select(item.id);}
      if(action==='credential'){const current=connections.data.items.find(p=>p.id===connections.data.activeId);return {token:current?.kind==='core'?connections.credential():''};}
      if(action==='configuration')return connections.configuration(body.id);
      if(action==='certificate-select'){const chosen=await dialog.showOpenDialog(window,{title:'클라이언트 인증서 선택',properties:['openFile'],filters:[{name:'PKCS#12 인증서',extensions:['p12','pfx']}]});return chosen.canceled?{cancelled:true}:connections.importCertificate(chosen.filePaths[0]);}
      if(action==='save')return connections.save(body);
      if(action==='select')return recovery.select(body.id);
      if(action==='cancel-retry'){recovery.cancelRetry();return {cancelled:true};}
      if(action==='remove'){connections.remove(body.id);return {removed:true};}
      if(action==='local-start'){
        if(!local.available())throw Error('로컬 음악 엔진이 포함되지 않은 배포본입니다.');
        const item=connections.local();return recovery.select(item.id);
      }
      if(action==='local-add'){
        if(!local.available())throw Error('로컬 음악 엔진이 포함되지 않은 배포본입니다.');
        const {activeId,items}=connections.data;
        if(items.find(item=>item.id===activeId)?.kind!=='local')throw Error('이 컴퓨터의 Core를 먼저 선택하세요.');
        const chosen=await dialog.showOpenDialog(window,{title:'음악 폴더 추가',properties:['openDirectory']});
        if(chosen.canceled)return {cancelled:true};
        if(connections.data.activeId!==activeId)throw Error('음악 소스가 변경됐습니다.');
        return {cancelled:false,job:await local.addFolder(chosen.filePaths[0])};
      }
      throw Error('지원하지 않는 연결 작업');
    });
    ipcMain.handle('music-core-output',async event=>{
      trusted(event);return publicOutput(await outputSnapshot());
    });
    if(requested){try {const saved=await connections.requested(requested);connections.select(saved.id);}catch{/* Keep the existing selection if a launch argument cannot be validated. */}}
    const selected=connections.data.items.find(item=>item.id===connections.data.activeId)||connections.data.items.at(-1);
    if(selected){await recovery.select(selected.id);return;}
    core=null;logStartup('first-run');await window.loadURL(setupURL);
  }).catch(error=>{logStartup('startup-error',{code:String(error?.code||'STARTUP_ERROR').match(/^[A-Z_]+$/)?.[0]||'STARTUP_ERROR'});dialog.showErrorBox('Music Core',error.message);app.quit();});
  app.on('window-all-closed',()=>app.quit());
}
