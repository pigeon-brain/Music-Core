const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
const {spawn}=require('node:child_process');
class LocalCore {
 constructor(directory,options={}){
  this.directory=path.join(directory,'local-core');this.go=options.runtime==='go';
  this.executable=options.executable||path.join(__dirname,'native/core',this.go?'MusicCoreGo':'MusicCoreLocal',this.go?(process.platform==='win32'?'music-core-go.exe':'music-core-go'):(process.platform==='win32'?'MusicCoreLocal.exe':'MusicCoreLocal'));
  this.databaseURL=options.databaseURL;this.controllerDirectory=options.controllerDirectory||path.join(__dirname,'controller');this.ffmpeg=options.ffmpeg||'ffmpeg';
  this.child=null;this.ready=null;this.stopping=null;this.generation=0;
 }
 available(){return fs.existsSync(this.executable);}
 start(){
  if(this.ready)return this.ready;
  const generation=this.generation;
  this.ready=this.launch(generation).catch(async error=>{if(generation===this.generation)await this.stop();throw error;});
  return this.ready;
 }
 async launch(generation){
  if(this.stopping)await this.stopping;
  if(generation!==this.generation)throw Error('로컬 음악 엔진 시작이 취소됐습니다.');
  if(!this.available())throw Error('이 배포본에는 로컬 Core 실행 파일이 없습니다.');
  if(this.go){
   if(!/^postgres(?:ql)?:\/\//.test(this.databaseURL||''))throw Error('Go 로컬 Core에는 초기화된 PostgreSQL 연결이 필요합니다.');
   if(fs.existsSync(path.join(this.directory,'library.db')))throw Error('기존 SQLite 라이브러리의 데이터 이전 검증이 필요합니다. 기존 Core를 사용하세요.');
  }
  fs.mkdirSync(this.directory,{recursive:true});
  const keyFile=path.join(this.directory,'core.key');
  this.token=fs.existsSync(keyFile)?fs.readFileSync(keyFile,'utf8').trim():crypto.randomBytes(32).toString('hex');
  if(this.token.length<24)throw Error('저장된 로컬 Core 인증 설정을 확인하세요.');
  if(!fs.existsSync(keyFile))fs.writeFileSync(keyFile,this.token,{mode:0o600,flag:'wx'});
  let env={...process.env},args=['--state-dir',this.directory];
  if(this.go){
   // The desktop child must not inherit operating roots, provider credentials
   // or browser auto-auth. PostgreSQL is explicitly configured.
   for(const name of Object.keys(env))if(/^(MUSIC_|NAVIDROME_)/.test(name))delete env[name];
   Object.assign(env,{MUSIC_DATABASE_URL:this.databaseURL,MUSIC_CORE_TOKEN:this.token,MUSIC_CONTROLLER_DIR:this.controllerDirectory,
    MUSIC_TRANSCODE_CACHE_DIR:path.join(this.directory,'transcodes'),MUSIC_ARTWORK_CACHE_DIR:path.join(this.directory,'artwork'),
    MUSIC_ALLOWED_ROOTS:'[]',MUSIC_SCAN_INTERVAL_SECONDS:'3600',MUSIC_ARTWORK_PRECACHE:'false',MUSIC_FFMPEG:this.ffmpeg});
   args=['--standalone','--desktop'];
  }else env.MUSIC_DESKTOP_TOKEN=this.token;
  const child=spawn(this.executable,args,{windowsHide:true,stdio:[this.go?'pipe':'ignore','pipe','pipe'],env});
  this.child=child;
  child.stderr.on('data',()=>{});
  child.stdin?.on('error',()=>{});
  child.once('exit',()=>{if(this.child===child){this.child=null;this.ready=null;this.address=null;}});
  const address=await new Promise((resolve,reject)=>{
   let text='',settled=false;
   const finish=(error,value)=>{if(settled)return;settled=true;clearTimeout(timer);child.stdout.off('data',data);child.off('error',failed);child.off('exit',exited);error?reject(error):resolve(value);};
   const failed=()=>finish(Error('로컬 음악 엔진 실행 실패'));
   const exited=()=>finish(Error('로컬 음악 엔진이 종료됐습니다.'));
   const data=chunk=>{
    text+=chunk.toString();if(Buffer.byteLength(text)>4096){finish(Error('로컬 음악 엔진 응답 오류'));return;}
    if(!text.includes('\n'))return;
    try{const {port}=JSON.parse(text.split('\n')[0]);if(!Number.isInteger(port)||port<1||port>65535)throw Error();finish(null,'http://127.0.0.1:'+port);}catch{finish(Error('로컬 음악 엔진 응답 오류'));}
   };
   const timer=setTimeout(()=>finish(Error('로컬 음악 엔진을 시작하지 못했습니다.')),20000);
   child.once('error',failed);child.once('exit',exited);child.stdout.on('data',data);
  });
  child.stdout.resume();
  for(let i=0;i<80;i++){
   if(generation!==this.generation||this.child!==child)throw Error('로컬 음악 엔진 시작이 취소됐습니다.');
   try{const response=await fetch(address+'/health',{signal:AbortSignal.timeout(1000)});if(response.ok){this.address=address;return address;}}catch{}
   await new Promise(resolve=>setTimeout(resolve,100));
  }
  throw Error('로컬 음악 엔진 연결 시간 초과');
 }
 async request(route,body){const address=await this.start();const response=await fetch(address+'/api'+route,{method:'POST',headers:{Authorization:'Bearer '+this.token,'Content-Type':'application/json'},body:JSON.stringify(body),signal:AbortSignal.timeout(10000)});const result=await response.json();if(!response.ok)throw Error(typeof result.detail==='string'?result.detail:'폴더 등록 실패');return result;}
 async addFolder(folder){await this.request('/desktop/allow-folder',{path:folder});const library=await this.request('/libraries',{name:path.basename(folder)||folder,path:folder});await this.request('/libraries/'+library.id+'/scans',{});return library;}
 stop(){
  const child=this.child;this.generation++;this.child=null;this.ready=null;this.address=null;
  if(!child)return this.stopping||Promise.resolve();
  const waiting=new Promise(resolve=>{
   let timer;const finish=()=>{clearTimeout(timer);resolve();};child.once('exit',finish);child.once('error',finish);
   if(child.exitCode!==null||child.signalCode!==null){finish();return;}
   if(this.go){child.stdin.end();timer=setTimeout(()=>child.kill(),8000);}
   else child.kill();
  });
  const completion=waiting.finally(()=>{if(this.stopping===completion)this.stopping=null;});
  this.stopping=completion;return completion;
 }
}
module.exports={LocalCore};
