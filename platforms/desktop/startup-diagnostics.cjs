const fs=require('node:fs'),path=require('node:path');
const {writeFileSync}=require('atomically');
const fields=['version','packaged','profile','source','connections','selected','phase','pid','parentPid','screen','code'];
const clean=value=>Object.fromEntries(fields.filter(key=>['string','number','boolean'].includes(typeof value?.[key])).map(key=>[key,value[key]]));
class StartupDiagnostics {
 constructor(directory,identity){this.file=path.join(directory,'connection-startup.json');this.identity=clean(identity);}
 record(value){
  // Diagnostics start before opening the settings store, and cannot reset it.
  // Keep a small journal across launches; never serialize URLs, tokens or errors.
  try{
   let previous;try{previous=JSON.parse(fs.readFileSync(this.file,'utf8'));}catch{}
   const entry={time:new Date().toISOString(),...this.identity,...clean(value)};
   const history=(Array.isArray(previous?.history)?previous.history:previous?.phase?[previous]:[])
    .slice(-19).map(row=>({time:row.time,...clean(row)}));
   writeFileSync(this.file,JSON.stringify({...entry,history:[...history,entry]}),{mode:0o600});
  }catch{/* A diagnostic write must never prevent playback or change settings. */}
 }
}
function savedSetupSelection(url,setupURL,data,recovery){
 if(url!==setupURL||recovery?.state||recovery?.pending||!data?.items?.length)return null;
 return data.items.find(item=>item.id===data.activeId)?.id||data.items.at(-1).id;
}
function reopenedSetupSelection(url,setupURL,data,recovery){
 if(url!==setupURL||recovery?.pending||!data?.items?.length)return null;
 return data.items.find(item=>item.id===data.activeId)?.id||data.items.at(-1).id;
}
module.exports={StartupDiagnostics,savedSetupSelection,reopenedSetupSelection};
