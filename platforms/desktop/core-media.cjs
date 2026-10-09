const fs=require('node:fs/promises'),path=require('node:path'),crypto=require('node:crypto');
const {createWriteStream,constants}=require('node:fs'),{Readable,Transform}=require('node:stream'),{pipeline}=require('node:stream/promises');
const digest=value=>crypto.createHash('sha256').update(value).digest('hex');
const sha=/^[a-f0-9]{64}$/,uuid=/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/i;
/** Only completed originals enter the account-isolated store; prefix stream cache is never eligible. */
class CoreMedia {
 constructor(directory){this.root=path.join(directory,'core-media');this.locks=new Map();this.verified=new Map();}
 scope(item,secret){if(!['core','local'].includes(item.kind)||!secret)throw Error('Core 연결을 확인하세요.');return digest(item.id+'\n'+(item.kind==='local'?'local':item.url)+'\n'+secret);}
 file(scope,hash){if(!sha.test(scope)||!sha.test(hash))throw Error('저장 파일 식별 오류');return path.join(this.root,scope,hash+'.audio');}
 async verifiedFile(scope,hash,bytes){
  const file=this.file(scope,hash),before=await fs.lstat(file);
  if(!before.isFile()||before.isSymbolicLink())throw Error('저장 파일 경로가 변경됐습니다.');
  const fd=await fs.open(file,constants.O_RDONLY|(constants.O_NOFOLLOW||0));
  try {
   const stat=await fd.stat();if(stat.dev!==before.dev||stat.ino!==before.ino||!stat.isFile())throw Error('저장 파일 경로가 변경됐습니다.');
   if(stat.size<=0||(bytes!==undefined&&stat.size!==bytes))throw Object.assign(Error('저장 파일 크기가 변경됐습니다. 다시 다운로드하세요.'),{code:'MUSIC_MEDIA_CORRUPT'});
   const stamp=[stat.dev,stat.ino,stat.size,stat.mtimeMs,stat.ctimeMs].join(':');
   if(this.verified.get(file)!==stamp){
    const hashValue=crypto.createHash('sha256');for await(const chunk of fd.createReadStream({autoClose:false}))hashValue.update(chunk);
    if(hashValue.digest('hex')!==hash)throw Object.assign(Error('저장 음악이 손상됐습니다. 다시 다운로드하세요.'),{code:'MUSIC_MEDIA_CORRUPT'});
    this.verified.delete(file);this.verified.set(file,stamp);while(this.verified.size>512)this.verified.delete(this.verified.keys().next().value);
   }
   return file;
  } finally {await fd.close();}
 }
 async ticket(item,secret,hash,bytes){
  const scope=this.scope(item,secret);
  try{await this.verifiedFile(scope,hash,bytes);}catch(e){if(e.code==='ENOENT')return null;throw e;}
  return 'music-core-file://player/stream?scope='+encodeURIComponent(item.id)+'&core_scope='+scope+'&revision='+hash;
 }
 download(item,secret,spec,maxBytes,net){
  const scope=this.scope(item,secret),previous=this.locks.get(scope)||Promise.resolve();
  const work=previous.then(()=>this.save(item,secret,scope,spec,maxBytes,net));
  const settled=work.catch(()=>{});this.locks.set(scope,settled);void settled.then(()=>{if(this.locks.get(scope)===settled)this.locks.delete(scope);});return work;
 }
 async save(item,secret,scope,spec,maxBytes,net){
  if(!spec||!uuid.test(spec.id)||!sha.test(spec.sha256)||!Number.isSafeInteger(spec.bytes)||spec.bytes<=0||
    !Number.isSafeInteger(maxBytes)||maxBytes<=0||maxBytes>32*1024**3)throw Error('다운로드 파일·저장 한도를 확인하세요.');
  const expected='/api/offline/assets/'+spec.id+'/content?revision='+spec.sha256;
  if(spec.content_url!==expected)throw Error('원본 다운로드 경로를 확인하세요.');
  const folder=path.join(this.root,scope),file=this.file(scope,spec.sha256);await fs.mkdir(folder,{recursive:true,mode:0o700});
  try{await this.verifiedFile(scope,spec.sha256,spec.bytes);return {bytes:spec.bytes,sha256:spec.sha256};}catch(e){if(!['ENOENT','MUSIC_MEDIA_CORRUPT'].includes(e.code))throw e;}
  const used=(await Promise.all((await fs.readdir(folder)).filter(n=>sha.test(n.slice(0,-6))&&n.endsWith('.audio')&&n!==spec.sha256+'.audio').map(n=>fs.stat(path.join(folder,n)).then(s=>s.size)))).reduce((a,b)=>a+b,0);
  if(used+spec.bytes>maxBytes)throw Error('오프라인 저장 한도를 넘었습니다.');
  const response=await require('./connection-http.cjs').request(item,secret,item.url.replace(/\/$/,'')+expected,
    {headers:{Authorization:'Bearer '+secret},redirect:'error'},net.fetch.bind(net));
  if(!response.ok||!response.body){await response.body?.cancel();throw Error('원본 다운로드 실패 ('+response.status+').');}
  const partial=file+'.'+crypto.randomUUID()+'.partial',hashValue=crypto.createHash('sha256');let bytes=0;
  try {
   await pipeline(Readable.fromWeb(response.body),new Transform({transform(chunk,_encoding,next){bytes+=chunk.length;hashValue.update(chunk);next(bytes>spec.bytes?Error('원본 크기가 변경됐습니다.'):null,chunk);}}),createWriteStream(partial,{flags:'wx',mode:0o600}));
   if(bytes!==spec.bytes||hashValue.digest('hex')!==spec.sha256)throw Error('원본 해시·크기 검증에 실패했습니다.');
   const fd=await fs.open(partial,'r+');try{await fd.sync();}finally{await fd.close();}
   await fs.rename(partial,file);return {bytes,sha256:spec.sha256};
  } finally {await fs.rm(partial,{force:true});}
 }
 async trim(item,secret,retained){
  const scope=this.scope(item,secret),folder=path.join(this.root,scope),keep=new Set(retained);
  if(!Array.isArray(retained)||retained.some(h=>!sha.test(h)))throw Error('저장 목록 식별 오류');
  let names;try{names=await fs.readdir(folder);}catch(e){if(e.code==='ENOENT')return;throw e;}
  for(const name of names)if(name.endsWith('.audio')&&sha.test(name.slice(0,-6))&&!keep.has(name.slice(0,-6))){const file=path.join(folder,name);await fs.unlink(file);this.verified.delete(file);}
 }
}
module.exports={CoreMedia};
