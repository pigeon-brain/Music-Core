const crypto=require('node:crypto');const {isDeepStrictEqual}=require('node:util');
const {ConnectionStore}=require('./connection-store.cjs');
const subsonic=require('./subsonic-client.cjs');
const sources=require('./source-client.cjs');
function origin(value){
 let url;try{url=new URL(String(value).trim());}catch{throw Error('서버 주소를 확인하세요.');}
 const loopback=['127.0.0.1','localhost','[::1]'].includes(url.hostname);
 if(!['https:','http:'].includes(url.protocol)||(url.protocol==='http:'&&!loopback)||url.username||url.password||url.search||url.hash||!['','/'].includes(url.pathname))throw Error('HTTPS 서버 주소를 입력하세요. 이 컴퓨터의 Core는 localhost HTTP도 사용할 수 있습니다.');
 return url.origin;
}
function sameScope(previous,item,oldTransport,transport,sameSecret){
 if(previous.kind!==item.kind||previous.url!==item.url)return false;
 if(item.kind==='core')return true;
 if((previous.username||'')!==item.username||(previous.auth||'password')!==item.auth)return false;
 const sourceFields=['libraryId','rootPath','region'];
 if(sourceFields.some(key=>(previous.source?.[key]||'')!==(item.source?.[key]||'')))return false;
 const headers=value=>new Map((value.headers||[]).map(row=>[row.name,row.value]));
 const basicUser=value=>value.basic?.enabled?(value.basic.sameCredentials?item.username:value.basic.username):null;
 if(!isDeepStrictEqual(headers(oldTransport),headers(transport))||basicUser(oldTransport)!==basicUser(transport)||
    oldTransport.certificate?.pfx!==transport.certificate?.pfx)return false;
 const owner=previous.source?.userId,verifiedOwner=item.source?.userId;
 if(owner&&verifiedOwner){
  if(String(owner)!==String(verifiedOwner))return false;
  if(['jellyfin','emby','audiobookshelf'].includes(item.kind))return true;
 }
 // Password changes retain a named account. An opaque replacement token
 // without a verified account ID must start with an empty device scope.
 return (item.auth==='password'&&!!item.username)||sameSecret();
}
class Connections {
 constructor(directory,storage){this.settings=new ConnectionStore(directory);this.file=this.settings.file;this.storage=storage;this.tokens=new Map();this.transports=new Map();this.certificates=new Map();}
 get data(){return this.settings.read();}
 write(data){this.settings.write(data);}
 list(localSupported){const data=this.data;return {items:data.items.map(({id,name,url,kind,username,auth,source})=>({id,name,url,kind,username,auth,source})),activeId:data.activeId,localSupported,fileSupported:true};}
 get(id){const item=this.data.items.find(p=>p.id===id);if(!item)throw Error('저장된 연결을 찾을 수 없습니다.');return item;}
 credential(id=this.data.activeId){const item=this.data.items.find(p=>p.id===id);if(!item)return '';if(this.tokens.has(item.id))return this.tokens.get(item.id);if(!item.secret)return '';try{return this.storage.decryptString(Buffer.from(item.secret,'base64'));}catch{throw Error('저장된 로그인 정보를 읽지 못했습니다. 접속 토큰을 다시 입력하세요.');}}
 protect(item,token,remember){delete item.secret;this.tokens.delete(item.id);if(!token)return;
  if(remember){if(!this.storage.isEncryptionAvailable()||this.storage.getSelectedStorageBackend?.()==='basic_text')throw Error('OS 보안 저장소를 사용할 수 없습니다. 로그인 정보 기억을 해제해 이번 실행에서만 연결하세요.');item.secret=this.storage.encryptString(token).toString('base64');}
  else this.tokens.set(item.id,token);
 }
 transport(id){const item=this.get(id);if(this.transports.has(id))return this.transports.get(id);if(!item.transportSecret)return {};
  try {const value=JSON.parse(this.storage.decryptString(Buffer.from(item.transportSecret,'base64')));this.transports.set(id,value);return value;}catch{throw Error('저장된 고급 연결 설정을 읽지 못했습니다.');}}
 hydrated(id){return {...this.get(id),transport:this.transport(id)};}
 configuration(id){const item=this.get(id),config=this.transport(id);return {id,name:item.name,url:item.url,kind:item.kind,username:item.username||'',source:item.source,auth:item.auth||'password',remember:!!item.secret||!!item.transportSecret,hasSecret:!!this.credential(id),advanced:{...config,headers:(config.headers||[]).map(row=>({name:row.name,value:''})),basic:{...config.basic,password:''},certificate:config.certificate?{name:config.certificate.name}:undefined}};}
 async importCertificate(file){const fs=require('node:fs/promises');if((await fs.stat(file)).size>1024*1024)throw Error('인증서 파일은 1MiB 이하로 선택하세요.');const ref=crypto.randomUUID();this.certificates.clear();this.certificates.set(ref,{pfx:(await fs.readFile(file)).toString('base64'),name:require('node:path').basename(file)});return {ref,name:require('node:path').basename(file)};}
 async save({id,name,url,token='',remember=true,kind='core',username='',auth='password',advanced,source}){
  if(!['core','subsonic',...sources.kinds].includes(kind))throw Error('지원하지 않는 음악 소스입니다.');
  if(!['password','apiKey','token'].includes(auth))throw Error('인증 방식을 확인하세요.');
  if(source!==undefined){if(!source||typeof source!=='object'||Array.isArray(source))throw Error('소스 설정을 확인하세요.');source=Object.fromEntries(Object.entries(source).filter(([key])=>['userId','libraryId','rootPath','region'].includes(key)));if(Object.values(source).some(value=>typeof value!=='string'||value.length>4096)||source.region&&!['us','eu'].includes(source.region))throw Error('소스 설정을 확인하세요.');}
  name=String(name||'').trim();username=String(username||'').trim();url=kind==='subsonic'?subsonic.serverURL(url):sources.kinds.has(kind)?sources.sourceURL(kind,url,source):origin(url);token=String(token||'');
  const data=this.data,previous=id?this.get(id):['core','subsonic'].includes(kind)?data.items.find(p=>p.kind===kind&&p.url===url&&(kind!=='subsonic'||p.username===username)):undefined;
  if(previous&&!['core','subsonic',...sources.kinds].includes(previous.kind))throw Error('이 연결은 서버 인증 설정을 사용하지 않습니다.');
  if(previous&&(previous.url!==url||previous.username!==username||previous.kind!==kind)&&!token)throw Error('서버·계정을 변경할 때 로그인 정보를 입력하세요.');
  if(!token&&previous){token=this.credential(previous.id);if(sources.kinds.has(kind))auth=previous.auth||auth;}
  if(!name||name.length>100||token.length>4096||kind==='subsonic'&&(!token||!['password','apiKey'].includes(auth)||auth==='password'&&!username))throw Error('서버 이름과 로그인 정보를 확인하세요.');
  const old=previous?.url===url&&previous.kind===kind?this.transport(previous.id):{};
  const config=require('./connection-http.cjs').options(advanced===undefined?old:advanced);
  if(advanced!==undefined)for(const row of config.headers)if(!row.value){const saved=old.headers?.find(value=>value.name.toLowerCase()===row.name.toLowerCase());if(saved)row.value=saved.value;}
  if(config.legacy&&auth==='apiKey')throw Error('레거시 인증은 사용자 이름·비밀번호 방식에서 사용하세요.');
  if(config.basic.enabled&&config.basic.sameCredentials&&auth==='apiKey')throw Error('API 키 방식에서는 HTTP 기본 인증 계정을 따로 입력하세요.');
  if(config.basic.enabled&&!config.basic.sameCredentials&&!config.basic.password&&old.basic?.username===config.basic.username)config.basic.password=old.basic.password;
  if(config.certificate?.ref){const cert=this.certificates.get(config.certificate.ref);if(!cert)throw Error('인증서 파일을 다시 선택하세요.');config.certificate={...cert,password:String(config.certificate.password||'')};}
  else if(config.certificate){if(!old.certificate)throw Error('인증서 파일을 선택하세요.');config.certificate=old.certificate;}
  if(config.certificate){if(!url.startsWith('https:'))throw Error('클라이언트 인증서는 HTTPS 서버에서 사용하세요.');try{require('node:tls').createSecureContext({pfx:Buffer.from(config.certificate.pfx,'base64'),passphrase:config.certificate.password});}catch{throw Error('인증서 파일 또는 암호를 확인하세요.');}}
  let item={id:previous?.id||crypto.randomUUID(),name,url,kind,username,auth,...(source||previous?.source?{source:source||previous.source}:{})};
  if(kind==='subsonic')await subsonic.jsonRequest({...item,transport:config},token,'ping');
  else if(sources.kinds.has(kind)){if(config.basic.enabled&&!['webdav','kodi'].includes(kind))throw Error('서비스 인증과 HTTP 기본 인증을 동시에 사용할 수 없습니다.');const authenticated=await sources.authenticate({...item,transport:config},token);token=authenticated.secret;item={...item,auth:authenticated.auth,...(authenticated.source?{source:authenticated.source}:{})};}
  else {
   if(config.basic.enabled&&token)throw Error('Core 접속 토큰과 HTTP 기본 인증은 같은 Authorization 헤더를 사용합니다. 프록시 인증은 사용자 정의 헤더로 설정하세요.');
   const response=await require('./connection-http.cjs').request({...item,transport:config},token,url+'/api/status',{headers:token?{Authorization:'Bearer '+token}:{},signal:AbortSignal.timeout(10000)});
   if(!response.ok)throw Error('Core 연결에 실패했습니다 ('+response.status+').');
   const text=await response.text();if(text.length>65536)throw Error('Core 응답이 올바르지 않습니다.');let status;try{status=JSON.parse(text);}catch{throw Error('Music Core 서버 주소인지 확인하세요.');}
   if(typeof status.user_id!=='string'||typeof status.file_count!=='number')throw Error('Music Core 서버 주소인지 확인하세요.');
  }
  if(previous&&!sameScope(previous,item,old,config,()=>{
   try{return this.credential(previous.id)===token;}catch{return false;}
  }))item.id=crypto.randomUUID();
  // Validate and encrypt first. A failed edit leaves both disk and session intact.
  const hasTransport=config.headers.length||config.basic.enabled||config.certificate||config.legacy;
  if(remember&&(token||hasTransport)&&(!this.storage.isEncryptionAvailable()||this.storage.getSelectedStorageBackend?.()==='basic_text'))throw Error('OS 보안 저장소를 사용할 수 없습니다. 로그인 정보 기억을 해제하세요.');
  if(remember){if(token)item.secret=this.storage.encryptString(token).toString('base64');if(hasTransport)item.transportSecret=this.storage.encryptString(JSON.stringify(config)).toString('base64');}
  data.items=data.items.filter(p=>p.id!==item.id);data.items.push(item);this.write(data);
  this.tokens.delete(item.id);if(!remember&&token)this.tokens.set(item.id,token);this.transports.delete(item.id);if(hasTransport)this.transports.set(item.id,config);this.certificates.clear();return {id:item.id};
 }
 async requested(url){
  url=origin(url);const saved=this.data.items.find(p=>p.kind==='core'&&p.url===url);
  // A launch argument chooses a saved server; it must not replace its credential.
  return saved?{id:saved.id}:this.save({name:'Music Core 서버',url});
 }
 select(id){const data=this.data;if(!data.items.some(p=>p.id===id))throw Error('저장된 연결을 찾을 수 없습니다.');if(data.activeId!==id){data.activeId=id;this.write(data);}}
 remove(id){const data=this.data;if(id===data.activeId)throw Error('사용 중인 연결은 삭제할 수 없습니다.');data.items=data.items.filter(p=>p.id!==id);this.write(data);this.tokens.delete(id);this.transports.delete(id);}
 local(){const data=this.data;let item=data.items.find(p=>p.kind==='local');if(!item){item={id:crypto.randomUUID(),name:'이 컴퓨터의 Core',url:'',kind:'local'};data.items.push(item);this.write(data);}return item;}
 async folder(folder){const fs=require('node:fs/promises'),path=require('node:path');const url=await fs.realpath(folder);if(!(await fs.stat(url)).isDirectory())throw Error('음악 폴더를 확인하세요.');const data=this.data;let item=data.items.find(p=>p.kind==='files'&&p.url===url);if(!item){item={id:crypto.randomUUID(),name:path.basename(url)||url,url,kind:'files'};data.items.push(item);this.write(data);}return item;}
}
module.exports={Connections,origin};
