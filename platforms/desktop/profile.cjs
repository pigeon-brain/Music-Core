const fs=require('node:fs'),path=require('node:path');
const directoryName='music-core-desktop';
function hasSavedConnection(directory){
 for(const name of ['connections.json','connections.json.backup']){
  try{const saved=JSON.parse(fs.readFileSync(path.join(directory,name),'utf8').replace(/^\uFEFF/,''));if(saved.items?.length)return true;}
  catch(error){if(error.code&&error.code!=='ENOENT')throw error;}
 }
 return false;
}
function configureProfile(app){
 // A release's package/product name must not choose a new configuration folder.
 // Explicit CLI profiles and development QA remain separate from real data.
 if(!app.isPackaged||app.commandLine.hasSwitch('user-data-dir'))return app.getPath('userData');
 const original=app.getPath('userData'),directory=path.join(app.getPath('appData'),directoryName);
 app.setPath('userData',directory);
 if(hasSavedConnection(directory))return directory;
 const candidates=[original,...['MusicCore','Music Core','music-core'].map(name=>path.join(app.getPath('appData'),name))]
  .filter(dir=>dir!==directory&&hasSavedConnection(dir));
 for(const candidate of candidates){
  try{
   let file=path.join(candidate,'connections.json'),saved;
   for(const name of ['connections.json','connections.json.backup']){
    try{const value=JSON.parse(fs.readFileSync(path.join(candidate,name),'utf8').replace(/^\uFEFF/,''));if(value.items?.length){file=path.join(candidate,name);saved=value;break;}}catch{}
   }
   if(!saved.items?.length)continue;
   fs.mkdirSync(directory,{recursive:true});fs.copyFileSync(file,path.join(directory,'connections.json'));
   const local=path.join(candidate,'local-core');if(fs.existsSync(local)&&!fs.existsSync(path.join(directory,'local-core')))fs.cpSync(local,path.join(directory,'local-core'),{recursive:true});
   break;
  }catch{/* Never replace an unreadable profile with empty settings. */}
 }
 return directory;
}
module.exports={configureProfile};
