const fs=require('node:fs'),path=require('node:path'),net=require('node:net');
const {execFile,spawn}=require('node:child_process');
const {promisify}=require('node:util');
const pipe='\\\\.\\pipe\\music-core-history-v2';
function readOnce(){return new Promise((resolve,reject)=>{
 const socket=net.createConnection(pipe);const chunks=[];let bytes=0,expected=null,prefix=0,done=false;
 const fail=error=>{if(done)return;done=true;clearTimeout(timer);socket.destroy();reject(error);};
 const timer=setTimeout(()=>fail(Error('MusicBee 기록 읽기 시간이 초과됐습니다.')),30000);
 socket.on('connect',()=>socket.write('snapshot\n'));
 socket.on('data',chunk=>{
  bytes+=chunk.length;if(bytes>16*1024*1024+32){fail(Error('기록 크기가 16MiB를 넘었습니다.'));return;}chunks.push(chunk);
  if(expected===null){const head=Buffer.concat(chunks);const end=head.indexOf(10);if(end<0){if(bytes>32)fail(Error('MusicBee 응답 형식이 올바르지 않습니다.'));return;}
   const number=head.subarray(0,end).toString('ascii');if(!/^\d{1,8}$/.test(number)||Number(number)>16*1024*1024){fail(Error('MusicBee 응답 크기가 올바르지 않습니다.'));return;}expected=Number(number);prefix=end+1;
  }
  if(bytes<prefix+expected)return;
  const content=Buffer.concat(chunks).subarray(prefix);if(bytes!==prefix+expected||!content.length||!content.toString('utf8',0,10).startsWith('File Path,')){fail(Error('MusicBee가 기록을 읽지 못했습니다.'));return;}
  done=true;clearTimeout(timer);socket.destroy();resolve({name:'MusicBee-live.csv',content_base64:content.toString('base64'),auto_match:true});
 });
 socket.on('error',error=>fail(Object.assign(Error('MusicBee 기록 도우미가 실행되지 않았습니다. 도우미를 설치한 뒤 다시 읽으세요.'),{code:error.code})));
 socket.on('close',()=>{if(!done)fail(Error('MusicBee 응답이 완료되기 전에 연결이 닫혔습니다. 다시 읽으세요.'));});
});}
function hostExecutable(appData){
 try{const value=JSON.parse(fs.readFileSync(path.join(appData,'MusicBee','MusicCoreHistory-host.json'),'utf8'));if(typeof value.exe==='string'&&path.basename(value.exe).toLowerCase()==='musicbee.exe'&&fs.existsSync(value.exe))return value.exe;}catch{}
 return [process.env['ProgramFiles(x86)'],process.env.ProgramFiles].filter(Boolean).map(folder=>path.join(folder,'MusicBee','MusicBee.exe')).find(file=>fs.existsSync(file));
}
async function read(){
 try{return await readOnce();}catch(error){if(error.code!=='ENOENT')throw error;}
 const appData=process.env.APPDATA||'';
 if(!fs.existsSync(path.join(appData,'MusicBee','Plugins','mb_MusicCoreHistory.dll')))throw Error('MusicBee 기록 도우미를 먼저 설치하세요.');
 const exe=hostExecutable(appData);if(!exe)throw Error('MusicBee를 실행한 뒤 다시 읽으세요.');
 const {stdout}=await promisify(execFile)('powershell.exe',['-NoProfile','-NonInteractive','-Command',"@(Get-Process MusicBee -ErrorAction SilentlyContinue).Count"],{windowsHide:true,timeout:5000,maxBuffer:1024});
 if(Number(stdout.trim())===0){const child=spawn(exe,[],{detached:true,stdio:'ignore',windowsHide:true});child.unref();}
 const deadline=Date.now()+15000;let last;
 do{await new Promise(resolve=>setTimeout(resolve,300));try{return await readOnce();}catch(error){last=error;if(error.code!=='ENOENT'&&error.code!=='EBUSY')throw error;}}while(Date.now()<deadline);
 throw last;
}
async function install(appData){
 // MusicBee registers installed plugins in its settings, not by merely finding
 // a DLL. Exit normally first so it can save its library and current settings.
 const stop=`$ErrorActionPreference='Stop';$taskMb=@(Get-Process MusicBee -ErrorAction SilentlyContinue);if($taskMb.Count -gt 1){throw 'MusicBee instances: close extra instances first'};$taskExe='';if($taskMb.Count){$taskExe=$taskMb[0].Path;$null=$taskMb[0].CloseMainWindow();if(-not $taskMb[0].WaitForExit(15000)){throw 'MusicBee is still saving; close it normally and retry'}};ConvertTo-Json -Compress @{exe=$taskExe}`;
 const result=await promisify(execFile)('powershell.exe',['-NoProfile','-NonInteractive','-Command',stop],{windowsHide:true,timeout:20000,maxBuffer:4096});
 const previous=JSON.parse(result.stdout.trim());
 try{
 const directory=path.join(appData,'MusicBee','Plugins');fs.mkdirSync(directory,{recursive:true});
 const source=path.join(__dirname,'native','musicbee','mb_MusicCoreHistory.dll');
 if(!fs.existsSync(source))throw Error('MusicBee 도우미가 포함된 Windows 앱으로 업데이트하세요.');
 fs.copyFileSync(source,path.join(directory,'mb_MusicCoreHistory.dll'));
 fs.copyFileSync(path.join(path.dirname(source),'LICENSE.txt'),path.join(directory,'MusicCoreHistory-LICENSE.txt'));
 const settings=path.join(appData,'MusicBee','MusicBee3Settings.ini');
 if(!fs.existsSync(settings))throw Error('MusicBee를 먼저 실행해 라이브러리를 등록하세요.');
 const original=fs.readFileSync(settings),text=original.toString('utf8');
 const escaped=path.join(directory,'mb_MusicCoreHistory.dll').replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;');
 const entry=`<State><Id>${escaped}</Id><Name>Music Core History</Name><Description>Read history on request</Description><Enabled>true</Enabled></State>`;
 let updated;
 if(/<State>\s*<Id>[^<]*mb_MusicCoreHistory\.dll<\/Id>[\s\S]*?<\/State>/i.test(text))updated=text.replace(/<State>\s*<Id>[^<]*mb_MusicCoreHistory\.dll<\/Id>[\s\S]*?<\/State>/i,entry);
 else if(text.includes('</SystemPlugin>'))updated=text.replace('</SystemPlugin>',entry+'</SystemPlugin>');
 else if(text.includes('<SystemPlugin />'))updated=text.replace('<SystemPlugin />','<SystemPlugin>'+entry+'</SystemPlugin>');
 else throw Error('MusicBee 설정의 플러그인 목록을 찾지 못했습니다. MusicBee 설정 → 플러그인 → 추가에서 도우미 DLL을 선택하세요.');
 const backup=settings+'.MusicCoreHistory-backup';if(!fs.existsSync(backup))fs.writeFileSync(backup,original);
 fs.writeFileSync(settings+'.MusicCoreHistory-tmp',updated);fs.renameSync(settings+'.MusicCoreHistory-tmp',settings);
 const exe=previous.exe||hostExecutable(appData);if(exe)fs.writeFileSync(path.join(appData,'MusicBee','MusicCoreHistory-host.json'),JSON.stringify({exe}));
 return {installed:true,restartRequired:!previous.exe};
 }finally{if(previous.exe){const child=spawn(previous.exe,[],{detached:true,stdio:'ignore',windowsHide:true});child.unref();}}
}
module.exports={read,install};
