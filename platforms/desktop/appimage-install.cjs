const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
const {spawn}=require('node:child_process');
const {verifyInstaller}=require('./update-installer-file.cjs');
/** Replace within the existing image's directory. A failed copy/rename must
 * leave the current image intact; keep a hard-link rollback until startup. */
function replaceImage(current,downloaded,item){
 const {version}=item;
 if(!path.isAbsolute(current)||!path.isAbsolute(downloaded)||!/^\d+\.\d+\.\d+$/.test(version))throw Error('Invalid AppImage update');
 const old=fs.lstatSync(current);if(!old.isFile())throw Error('AppImage must be a regular file');
 const backup=current+'.musiccore-rollback-'+version,temporary=current+'.musiccore-update-'+crypto.randomUUID();
 if(fs.existsSync(backup))throw Error('An unverified rollback is already present');
 try{
  fs.copyFileSync(downloaded,temporary,fs.constants.COPYFILE_EXCL);
  const fd=fs.openSync(temporary,'r');
  try{
   verifyInstaller(fd,item);
   fs.fchmodSync(fd,old.mode&0o777);fs.fsyncSync(fd);
  }finally{fs.closeSync(fd);}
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
// Keep the restart outside both Electron processes and outside the old
// AppImage mount. A stopped candidate can be replaced without killing an app.
const restartScript=String.raw`
image=$1 backup=$2 parent=$3 version=$4 confirm_timeout=$5
shift 5
restore() {
 if [ -f "$backup" ]; then /bin/mv -fT -- "$backup" "$image"; else return 1; fi
}
tries=0
while kill -0 "$parent" 2>/dev/null; do
 if [ "$tries" -ge 30 ]; then restore; exit; fi
 /bin/sleep 1
 tries=$((tries + 1))
done
"$image" "$@" &
candidate=$!
tries=0
while [ -f "$backup" ]; do
 if ! kill -0 "$candidate" 2>/dev/null; then
  if restore; then
   export MUSICCORE_APPIMAGE_ROLLBACK_VERSION="$version"
   exec "$image" "$@"
  fi
  exit
 fi
 if [ "$tries" -ge "$confirm_timeout" ]; then restore; exit; fi
 /bin/sleep 1
 tries=$((tries + 1))
done
`;
function launchImage(current,backup,parentPid,version,args,confirmTimeout=120){
 if(!Number.isSafeInteger(confirmTimeout)||confirmTimeout<1||confirmTimeout>120)throw Error('Invalid AppImage confirmation timeout');
 const env={...process.env,APPIMAGE_SILENT_INSTALL:'true'};
 for(const key of ['APPIMAGE','APPDIR','ARGV0','OWD'])delete env[key];
 return new Promise((resolve,reject)=>{
  const child=spawn('/bin/sh',['-c',restartScript,'musiccore-update',current,backup,String(parentPid),version,String(confirmTimeout),...args],
   {cwd:path.dirname(current),env,detached:true,stdio:'ignore'});
  child.once('error',reject);
  child.once('spawn',()=>{child.unref();resolve();});
 });
}
module.exports={replaceImage,confirmImage,launchImage};
