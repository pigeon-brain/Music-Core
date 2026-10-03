const fs=require('node:fs');const path=require('node:path');const crypto=require('node:crypto');const {spawn}=require('node:child_process');
class LocalCore {
 constructor(directory){this.directory=path.join(directory,'local-core');this.executable=path.join(__dirname,'native/core/MusicCoreLocal',process.platform==='win32'?'MusicCoreLocal.exe':'MusicCoreLocal');this.child=null;this.ready=null;}
 available(){return fs.existsSync(this.executable);}
 start(){if(this.ready)return this.ready;this.ready=this.launch().catch(e=>{this.stop();throw e;});return this.ready;}
 async launch(){
  if(!this.available())throw Error('이 배포본에는 로컬 Core 실행 파일이 없습니다.');
  fs.mkdirSync(this.directory,{recursive:true});const keyFile=path.join(this.directory,'core.key');this.token=fs.existsSync(keyFile)?fs.readFileSync(keyFile,'utf8').trim():crypto.randomBytes(32).toString('hex');if(!fs.existsSync(keyFile))fs.writeFileSync(keyFile,this.token,{mode:0o600});
  this.child=spawn(this.executable,['--state-dir',this.directory],{windowsHide:true,stdio:['ignore','pipe','pipe'],env:{...process.env,MUSIC_DESKTOP_TOKEN:this.token}});
  const address=await new Promise((resolve,reject)=>{let text='';const timer=setTimeout(()=>reject(Error('로컬 음악 엔진을 시작하지 못했습니다.')),20000);
   this.child.once('error',()=>{clearTimeout(timer);reject(Error('로컬 음악 엔진 실행 실패'));});
   this.child.once('exit',()=>{clearTimeout(timer);this.ready=null;reject(Error('로컬 음악 엔진이 종료됐습니다.'));});
   this.child.stdout.on('data',chunk=>{text+=chunk.toString();if(text.includes('\n')){clearTimeout(timer);try{const {port}=JSON.parse(text.split('\n')[0]);if(!Number.isInteger(port)||port<1||port>65535)throw Error();resolve('http://127.0.0.1:'+port);}catch{reject(Error('로컬 음악 엔진 응답 오류'));}}});
   this.child.stderr.on('data',()=>{});
  });
  for(let i=0;i<80;i++){try {const response=await fetch(address+'/health',{signal:AbortSignal.timeout(1000)});if(response.ok){this.address=address;return address;}} catch{}await new Promise(r=>setTimeout(r,100));}
  throw Error('로컬 음악 엔진 연결 시간 초과');
 }
 async request(route,body){const address=await this.start();const response=await fetch(address+'/api'+route,{method:'POST',headers:{Authorization:'Bearer '+this.token,'Content-Type':'application/json'},body:JSON.stringify(body),signal:AbortSignal.timeout(10000)});const result=await response.json();if(!response.ok)throw Error(typeof result.detail==='string'?result.detail:'폴더 등록 실패');return result;}
 async addFolder(folder){await this.request('/desktop/allow-folder',{path:folder});const library=await this.request('/libraries',{name:path.basename(folder)||folder,path:folder});await this.request('/libraries/'+library.id+'/scans',{});}
 stop(){this.child?.kill();this.child=null;this.ready=null;}
}
module.exports={LocalCore};
