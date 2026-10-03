const fs=require('node:fs/promises'),path=require('node:path');
async function prepareLinux(folder){
 const binary=path.join(folder,'MusicCore');
 await fs.chmod(binary,0o755);
 await fs.chmod(path.join(folder,'chrome_crashpad_handler'),0o755);
 await fs.chmod(path.join(folder,'chrome-sandbox'),0o755);
 await fs.copyFile(path.join(__dirname,'linux/install.sh'),path.join(folder,'install.sh'));
 await fs.chmod(path.join(folder,'install.sh'),0o755);
 await fs.copyFile(path.join(__dirname,'linux/music-core.svg'),path.join(folder,'music-core.svg'));
 await fs.copyFile(path.join(__dirname,'linux/README.md'),path.join(folder,'README-Linux.md'));
}
module.exports={prepareLinux};
