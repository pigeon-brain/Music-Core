const fs=require('node:fs'),path=require('node:path');
const {writeFileSync}=require('atomically');
const keys=['music-core.volume','music-core.stream-profile','music-core.sidebar-collapsed','music-core.album-view','music-core-page-size','music-core-player-layout'];
function preferences(values){return Object.fromEntries(keys.filter(k=>typeof values?.[k]==='string'&&values[k].length<=16384).map(k=>[k,values[k]]));}
async function migrate({BrowserWindow,session,window,origin,id,directory}){
 const file=path.join(directory,'player-origin-migration.json');let done={};try{done=JSON.parse(fs.readFileSync(file,'utf8'));}catch{}
 if(done[id])return;
 const legacy=new BrowserWindow({show:false,webPreferences:{nodeIntegration:false,contextIsolation:true,sandbox:true}});
 const wc=legacy.webContents;
 session.webRequest.onBeforeRequest({urls:['<all_urls>']},(request,callback)=>callback({cancel:request.webContentsId===wc.id&&request.resourceType!=='mainFrame'}));
 let timer;
 try{
  const source=await Promise.race([(async()=>{
   await wc.loadURL(origin+'/');
   if(new URL(wc.getURL()).origin!==origin)throw Error('Unexpected legacy origin');
   return wc.executeJavaScript(`Object.fromEntries(${JSON.stringify(keys)}.map(key=>[key,localStorage.getItem(key)]))`);
  })(),new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error('Legacy preference migration timeout')),8000);})]);
  const values=preferences(source);
  await window.loadURL('music-core://player/bootstrap.html');
  await window.webContents.executeJavaScript(`(()=>{const values=${JSON.stringify(values)};for(const [key,value] of Object.entries(values))if(localStorage.getItem(key)===null)localStorage.setItem(key,value);})()`);
  writeFileSync(file,JSON.stringify({...done,[id]:true}),{mode:0o600});
 }finally{clearTimeout(timer);session.webRequest.onBeforeRequest(null);legacy.destroy();}
}
module.exports={migrate,preferences,keys};
