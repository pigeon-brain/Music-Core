const path=require('node:path'),fs=require('node:fs');
const platform=process.argv[2],input=process.argv[3],output=process.argv[4];
if(!['win32','linux'].includes(platform)||!input||!output)throw Error('Use installer.cjs win32|linux prepackaged output');
const {build,Platform}=require('electron-builder');
const version=require('./package.json').version;
const windowsIcon=path.join(__dirname,'windows/music-core.ico');
const config={appId:'org.musiccore.desktop',productName:'Music Core',executableName:'MusicCore',
 directories:{output:path.resolve(output)},electronVersion:require('./package.json').devDependencies.electron,
 publish:{provider:'generic',url:'https://updates.musiccore.invalid/api/player-updates/'},
 nsis:{oneClick:true,perMachine:false,deleteAppDataOnUninstall:false,runAfterFinish:true,
   installerIcon:windowsIcon,uninstallerIcon:windowsIcon,installerHeaderIcon:windowsIcon},
 win:{target:[{target:'nsis',arch:['x64']}],artifactName:`MusicCore-${version}-Setup-x64.exe`,icon:windowsIcon,signAndEditExecutable:false},
 linux:{target:[{target:'AppImage',arch:['x64']}],artifactName:`MusicCore-${version}-x64.AppImage`,category:'AudioVideo',
   icon:path.join(__dirname,'linux/music-core.svg'),syncDesktopName:true,executableArgs:[]},
 electronUpdaterCompatibility:'>=6.8.9'};
void build({projectDir:__dirname,prepackaged:path.resolve(input),targets:(platform==='win32'?Platform.WINDOWS:Platform.LINUX).createTarget(platform==='win32'?'nsis':'AppImage'),config,publish:'never'}).then(files=>{
 const crypto=require('node:crypto'),suffix=platform==='win32'?'.exe':'.AppImage';
 const installer=files.find(file=>file.endsWith(suffix));if(!installer)throw Error('Installer missing');
 const bytes=fs.readFileSync(installer),row={name:path.basename(installer),bytes:bytes.length,sha256:crypto.createHash('sha256').update(bytes).digest('hex'),sha512:crypto.createHash('sha512').update(bytes).digest('base64')};
 fs.writeFileSync(path.join(output,platform==='win32'?'windows-installer.json':'linux-installer.json'),JSON.stringify(row,null,2)+'\n');
}).catch(error=>{console.error(error.message);process.exitCode=1;});
