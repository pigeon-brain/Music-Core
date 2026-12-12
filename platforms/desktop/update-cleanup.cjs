const fs=require('node:fs'),path=require('node:path');
function receiptPath(app){return path.join(app.getPath('userData'),'player-update-install.json');}
function recordInstall(app,updater,version){
 const expected=path.join(require('electron-updater/out/AppAdapter').getAppCacheDir(),'music-core-desktop-updater');
 if(path.resolve(updater.downloadedUpdateHelper.cacheDir)!==path.resolve(expected))throw Error('Unexpected updater cache');
 const receipt=receiptPath(app),temporary=receipt+'.tmp';
 fs.writeFileSync(temporary,JSON.stringify({version,cache:expected})+'\n',{mode:0o600});fs.renameSync(temporary,receipt);
}
function clearRecordedInstall(app,version){
 const receipt=receiptPath(app);let value;try{value=JSON.parse(fs.readFileSync(receipt,'utf8'));}catch{return;}
 const expected=path.join(require('electron-updater/out/AppAdapter').getAppCacheDir(),'music-core-desktop-updater');
 if(value?.version!==version||value.cache!==expected)return;
 fs.rmSync(expected,{recursive:true,force:true});fs.unlinkSync(receipt);
}
function confirmInstall(app){clearRecordedInstall(app,app.getVersion());}
module.exports={recordInstall,confirmInstall,clearRecordedInstall};
