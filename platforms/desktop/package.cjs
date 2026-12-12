const fsSync=require('node:fs'),pathSync=require('node:path');
const platform=process.argv[2];
if(!['win32','linux'].includes(platform))throw Error('Unsupported target');
const suppliedGo=process.argv.find(a=>a.startsWith('--go-core-dir='))?.slice(14);
const checkedGo=suppliedGo?require('./desktop-go-package.cjs').verify(pathSync.resolve(suppliedGo),platform):null;
const suppliedCore=process.argv.find(a=>a.startsWith('--local-core-dir='))?.slice(17);
if(suppliedGo&&(suppliedCore||process.argv.includes('--with-local-core')))throw Error('Choose one local Core runtime');
if(suppliedCore&&platform!=='linux')throw Error('--local-core-dir is supported for Linux');
const localCoreDir=suppliedCore?pathSync.resolve(suppliedCore):pathSync.join(__dirname,'native/core/MusicCoreLocal');
const withLocalCore=process.argv.includes('--with-local-core')||!!suppliedCore;
if(withLocalCore&&platform==='linux'){
  const executable=pathSync.join(localCoreDir,'MusicCoreLocal');
  if(!fsSync.existsSync(executable)||fsSync.readFileSync(executable).subarray(0,4).toString('hex')!=='7f454c46')throw Error('Build the local Core on Linux first');
}
require('./build-connection-validator.cjs');
const bundle=pathSync.join(__dirname,'../../controller/dist');
if(!fsSync.existsSync(pathSync.join(bundle,'connect.html')))throw Error('Build the common Controller first');
const destination=pathSync.resolve(__dirname,'controller');
if(pathSync.dirname(destination)!==pathSync.resolve(__dirname))throw Error('Invalid Controller destination');
fsSync.rmSync(destination,{recursive:true,force:true});
fsSync.cpSync(bundle,destination,{recursive:true});
if(platform==='win32'&&!fsSync.existsSync(pathSync.join(__dirname,'native/taskbar-preview.node')))throw Error('Build the Windows taskbar adapter first');
void import('@electron/packager').then(async({packager})=>{
  // Keep the self-contained native helper on disk; execFile must not extract it from ASAR.
  const result=await packager({dir:__dirname,name:'MusicCore',platform,arch:'x64',out:process.argv.find(a=>a.startsWith('--out='))?.slice(6)||pathSync.join(__dirname,'dist'),overwrite:true,asar:false,
    electronZipDir:process.argv.find(a=>a.startsWith('--electron-zip-dir='))?.slice(19),
    ...(platform==='win32'?{icon:pathSync.join(__dirname,'windows/music-core.ico')}:{}),
    ignore:[/^\/(dist|tests|linux|windows|native\/windows|native\/taskbar)(\/|$)/,/^\/(build-local-core\.py|build-taskbar\.py|build-connection-validator\.cjs|local_core\.py|package\.cjs|installer\.cjs|linux-package\.cjs|desktop-go-package\.cjs)$/,/\.pdb$/,checkedGo?/^\/native\/core(\/|$)/:/^never-match$/,platform==='linux'?(withLocalCore&&!suppliedCore?/^\/native\/(?!core\/)/:/^\/native(\/|$)/):/^never-match$/]});
  const fs=require('node:fs/promises'),path=require('node:path');
  for(const folder of result){
    if(checkedGo)require('./desktop-go-package.cjs').copy(checkedGo,path.join(folder,'resources/app'));
    if(suppliedCore){
      const target=path.join(folder,'resources/app/native/core/MusicCoreLocal');
      await fs.mkdir(path.dirname(target),{recursive:true});
      await fs.cp(localCoreDir,target,{recursive:true});
      await fs.chmod(path.join(target,'MusicCoreLocal'),0o755);
    }
    await fs.copyFile(path.join(__dirname,'node_modules/music-metadata/LICENSE.txt'),path.join(folder,'LICENSE-music-metadata.txt'));
    await fs.copyFile(path.join(__dirname,'node_modules/ajv/LICENSE'),path.join(folder,'LICENSE-Ajv.txt'));
    await fs.copyFile(path.join(__dirname,'../../LICENSE'),path.join(folder,'LICENSE-MusicCore.txt'));
    if(platform==='win32')await fs.copyFile(path.join(__dirname,'native/taskbar/include/LICENSE-Node.txt'),path.join(folder,'LICENSE-Node-API.txt'));
    await fs.copyFile(path.join(__dirname,'README.md'),path.join(folder,'README-MusicCore.md'));
    await fs.copyFile(path.join(__dirname,'README.md'),path.join(folder,'사용설명서.md'));
    if(platform==='linux')await require('./linux-package.cjs').prepareLinux(folder);
  }
  console.log(result.join('\n'));
}).catch(error=>{console.error(error.message);process.exitCode=1;});
