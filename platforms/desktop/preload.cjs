const {contextBridge,ipcRenderer}=require('electron');
ipcRenderer.on('music-core-visibility',(_event,visible)=>window.dispatchEvent(new CustomEvent('music-core-host-visibility',{detail:visible===true})));
contextBridge.exposeInMainWorld('MusicCorePlayerWindow',{set:state=>ipcRenderer.invoke('music-core-player-window',state)});
contextBridge.exposeInMainWorld('MusicCoreDesktop',{platform:process.platform,snapshot:()=>ipcRenderer.invoke('music-core-output')});
contextBridge.exposeInMainWorld('MusicCoreHost',{request:(action,body)=>ipcRenderer.invoke('music-core-connections',action,body)});
if(process.platform==='win32'){
  const listen=(channel,listener)=>{const receive=(_event,value)=>listener(value);ipcRenderer.on(channel,receive);return()=>ipcRenderer.removeListener(channel,receive);};
  contextBridge.exposeInMainWorld('MusicCoreTaskbar',{
    update:value=>ipcRenderer.invoke('music-core-taskbar-update',value),
    reset:()=>ipcRenderer.invoke('music-core-taskbar-reset'),
    onRequest:listener=>listen('music-core-taskbar-request',listener),
    onCommand:listener=>listen('music-core-taskbar-command',listener),
    respond:(id,pixels)=>ipcRenderer.send('music-core-taskbar-bitmap',id,pixels)
  });
}
