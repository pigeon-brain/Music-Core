const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
/** Replace within the existing image's directory. A failed copy/rename must
 * leave the current image intact; keep a hard-link rollback until startup. */
function replaceImage(current,downloaded,version){
 if(!path.isAbsolute(current)||!path.isAbsolute(downloaded)||!/^\d+\.\d+\.\d+$/.test(version))throw Error('Invalid AppImage update');
 const old=fs.lstatSync(current);if(!old.isFile())throw Error('AppImage must be a regular file');
 const backup=current+'.musiccore-rollback-'+version,temporary=current+'.musiccore-update-'+crypto.randomUUID();
 if(fs.existsSync(backup))throw Error('An unverified rollback is already present');
 try{
  fs.copyFileSync(downloaded,temporary,fs.constants.COPYFILE_EXCL);fs.chmodSync(temporary,old.mode&0o777);
  const fd=fs.openSync(temporary,'r');try{fs.fsyncSync(fd);}finally{fs.closeSync(fd);}
  fs.linkSync(current,backup);
  try{fs.renameSync(temporary,current);}catch(error){fs.unlinkSync(backup);throw error;}
  return backup;
 }finally{if(fs.existsSync(temporary))fs.unlinkSync(temporary);}
}
function confirmImage(current,version){
 if(!current||!path.isAbsolute(current)||!/^\d+\.\d+\.\d+$/.test(version))return;
 const backup=current+'.musiccore-rollback-'+version;
 if(fs.existsSync(backup)&&fs.lstatSync(backup).isFile())fs.unlinkSync(backup);
}
module.exports={replaceImage,confirmImage};
