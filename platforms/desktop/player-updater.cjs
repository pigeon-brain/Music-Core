const {candidate,fileURL}=require('./update-contract.cjs');
/** The renderer selects a version, never an executable URL or command. */
class PlayerUpdater {
 constructor(app,getConnection,fetcher){this.app=app;this.getConnection=getConnection;this.fetcher=fetcher;this.state={phase:'idle',percent:0};this.updater=null;this.pending=null;}
 async check(){
  if(['downloading','ready','installing'].includes(this.state.phase))return {...this.feed,installable:true};
  const {row,secret}=this.getConnection();
  const request=require('./connection-http.cjs').request;
  let response=await request(row,secret,row.url+'/api/player-updates/player-update.json',{signal:AbortSignal.timeout(12000),headers:secret?{Authorization:'Bearer '+secret}:{}},this.fetcher);
  const privateChannel=response.ok;
  if(response.status===404)response=await request(row,secret,row.url+'/assets/player-update.json',{signal:AbortSignal.timeout(12000),headers:secret?{Authorization:'Bearer '+secret}:{}},this.fetcher);
  if(!response.ok)throw Error('업데이트 정보를 확인하지 못했습니다.');
  const reader=response.body.getReader();let bytes=0;const chunks=[];
  try{while(true){const part=await reader.read();if(part.done)break;bytes+=part.value.length;if(bytes>16384)throw Error('업데이트 정보가 너무 큽니다.');chunks.push(Buffer.from(part.value));}}finally{await reader.cancel();}
  const raw=Buffer.concat(chunks);
  if(privateChannel)require('./update-signature.cjs').verifyManifest(raw,response.headers.get('X-Music-Core-Update-Signature'));
  const feed=JSON.parse(raw.toString('utf8'));let installable=false;
  if(privateChannel&&this.app.isPackaged&&(process.platform==='win32'||process.env.APPIMAGE)){
   try{const item=candidate(feed,process.platform==='win32'?'windows':'linux',this.app.getVersion());fileURL(row.url,item);this.pending={item,row,secret};installable=true;}catch{this.pending=null;}
  }else this.pending=null;
  this.feed=feed;this.state={phase:'idle',percent:0};return {...feed,installable};
 }
 snapshot(){return {...this.state};}
 async download(version){
  if(this.state.phase==='ready')return this.snapshot();
  if(this.state.phase==='downloading')return this.snapshot();
  if(!this.pending||this.pending.item.version!==version)throw Error('업데이트를 먼저 다시 확인하세요.');
  const {item,row,secret}=this.pending,target=fileURL(row.url,item);
  const {Provider}=require('electron-updater/out/providers/Provider');
  const {ElectronHttpExecutor}=require('electron-updater/out/electronHttpExecutor');
  class FixedProvider extends Provider {
   constructor(_configuration,_updater,runtimeOptions){super(runtimeOptions);}
   async getLatestVersion(){return {version:item.version,files:[{url:item.name,sha512:item.sha512,size:item.bytes}],releaseDate:new Date(0).toISOString()};}
   resolveFiles(){return [{url:target,info:{url:item.name,sha512:item.sha512,size:item.bytes}}];}
  }
  class PrivateExecutor extends ElectronHttpExecutor {
   createRequest(options,callback){
    const address=new URL(`${options.protocol}//${options.hostname||options.host}${options.port?':'+options.port:''}${options.path}`);
    if(address.href!==target.href)throw Error('허용되지 않은 업데이트 주소입니다.');
    return super.createRequest(options,response=>{
     callback(response);
     const length=Number(response.headers['content-length']);if(response.statusCode===200&&length&&length!==item.bytes){response.destroy(Error('Update size mismatch'));return;}
     let received=0;response.on('data',part=>{received+=part.length;if(received>item.bytes)response.destroy(Error('Update too large'));});
    });
   }
   addRedirectHandlers(request,_options,reject){request.on('redirect',()=>{request.abort();reject(Error('업데이트 다운로드의 리디렉션은 허용되지 않습니다.'));});}
  }
  const {NsisUpdater,AppImageUpdater}=require('electron-updater');
  class SafeAppImageUpdater extends AppImageUpdater {
   doInstall(){
    const current=process.env.APPIMAGE;if(!current||!this.installerPath)throw Error('현재 AppImage 위치를 확인하세요.');
    const backup=require('./appimage-install.cjs').replaceImage(current,this.installerPath,item.version);
    void this.spawnLog(current,[],{...process.env,APPIMAGE_SILENT_INSTALL:'true'}).catch(()=>{
     try{require('node:fs').renameSync(backup,current);}catch{}
     this.dispatchError(Error('새 앱을 실행하지 못했습니다. 복구 파일을 보존했습니다.'));
    });
    return true;
   }
  }
  const updater=process.platform==='win32'?new NsisUpdater():new SafeAppImageUpdater();
  updater.logger=null;updater.autoDownload=false;updater.autoInstallOnAppQuit=false;updater.allowDowngrade=false;
  updater.disableDifferentialDownload=true;updater.disableWebInstaller=true;
  updater.httpExecutor=new PrivateExecutor();updater.requestHeaders=secret?{Authorization:'Bearer '+secret}:{};
  updater.setFeedURL({provider:'custom',updateProvider:FixedProvider});
  updater.on('error',()=>{this.state={phase:'error',percent:0,message:'업데이트 파일을 받거나 검증하지 못했습니다. 기존 앱은 유지됩니다.'};});
  updater.on('download-progress',progress=>{this.state={phase:'downloading',percent:Math.max(0,Math.min(100,Math.floor(progress.percent)))};});
  this.updater=updater;this.state={phase:'downloading',percent:0};
  this.operation=(async()=>{
   const checked=await updater.checkForUpdates();if(!checked||checked.updateInfo.version!==item.version)throw Error('업데이트 버전이 바뀌었습니다.');
   const paths=await updater.downloadUpdate();
   const fs=require('node:fs'),crypto=require('node:crypto');
   if(paths.length!==1||fs.statSync(paths[0]).size!==item.bytes)throw Error('업데이트 크기가 일치하지 않습니다.');
   const hash=crypto.createHash('sha256');for await(const part of fs.createReadStream(paths[0]))hash.update(part);
   if(hash.digest('hex')!==item.sha256)throw Error('업데이트 해시가 일치하지 않습니다.');
   this.state={phase:'ready',percent:100};
  })().catch(()=>{this.state={phase:'error',percent:0,message:'업데이트 파일을 받거나 검증하지 못했습니다. 기존 앱은 유지됩니다.'};});
  return this.snapshot();
 }
 install(){
  if(this.state.phase!=='ready'||!this.updater)throw Error('검증된 업데이트를 먼저 받으세요.');
  require('./update-cleanup.cjs').recordInstall(this.app,this.updater,this.pending.item.version);
  this.state={phase:'installing',percent:100};setTimeout(()=>this.updater.quitAndInstall(true,true),500);return this.snapshot();
 }
}
module.exports={PlayerUpdater};
