const fs=require('node:fs/promises');
const path=require('node:path');

const partialName=/^[a-f0-9]{64}\.audio\.[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}\.partial$/;

function cacheWrite(locks,scope,run){
 const work=(locks.get(scope)||Promise.resolve()).then(run);
 const settled=work.catch(()=>{});
 locks.set(scope,settled);
 void settled.then(()=>{if(locks.get(scope)===settled)locks.delete(scope);});
 return work;
}

async function cacheEntries(folder){
 try{return await fs.readdir(folder,{withFileTypes:true});}
 catch(error){if(error.code==='ENOENT')return [];throw error;}
}

// Call from the scope's write queue. Completed files, including resumable
// staging, use the separate .audio suffix.
async function removeInterruptedWrites(folder,entries){
 for(const entry of entries){
  if(entry.isFile()&&partialName.test(entry.name))await fs.rm(path.join(folder,entry.name),{force:true});
 }
}

module.exports={cacheWrite,cacheEntries,removeInterruptedWrites};
