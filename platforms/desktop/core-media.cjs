const fs=require('node:fs/promises'),path=require('node:path'),crypto=require('node:crypto');
const {createWriteStream,constants}=require('node:fs'),{Readable,Transform}=require('node:stream'),{pipeline}=require('node:stream/promises');
const {cacheWrite,cacheEntries,removeInterruptedWrites}=require('./offline-cache-files.cjs');
const digest=value=>crypto.createHash('sha256').update(value).digest('hex');
const resumable=/^([a-f0-9]{64})\.audio\.resume$/;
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
 async ticket(item,secret,hash,bytes,repairable=false){
  const scope=this.scope(item,secret);
  try{await this.verifiedFile(scope,hash,bytes);}catch(e){if(e.code==='ENOENT'||repairable&&e.code==='MUSIC_MEDIA_CORRUPT')return null;throw e;}
  return 'music-core-file://player/stream?scope='+encodeURIComponent(item.id)+'&core_scope='+scope+'&revision='+hash;
 }
 download(item,secret,spec,maxBytes,net){
  const scope=this.scope(item,secret);
  return cacheWrite(this.locks,scope,()=>this.save(item,secret,scope,spec,maxBytes,net));
 }
 async save(item,secret,scope,spec,maxBytes,net){
  if(!spec||!uuid.test(spec.id)||!sha.test(spec.sha256)||!Number.isSafeInteger(spec.bytes)||spec.bytes<=0||
    !Number.isSafeInteger(maxBytes)||maxBytes<=0||maxBytes>32*1024**3)throw Error('다운로드 파일·저장 한도를 확인하세요.');
  const expected='/api/offline/assets/'+spec.id+'/content?revision='+spec.sha256;
  if(spec.content_url!==expected)throw Error('원본 다운로드 경로를 확인하세요.');
  const folder=path.join(this.root,scope),file=this.file(scope,spec.sha256);await fs.mkdir(folder,{recursive:true,mode:0o700});
  try{await this.verifiedFile(scope,spec.sha256,spec.bytes);return {bytes:spec.bytes,sha256:spec.sha256};}catch(e){if(!['ENOENT','MUSIC_MEDIA_CORRUPT'].includes(e.code))throw e;}
  const entries=await cacheEntries(folder);
  await removeInterruptedWrites(folder,entries);
  const partial=file+'.resume';
  let prefix=await fs.lstat(partial).catch(e=>{if(e.code!=='ENOENT')throw e;return null;});
  if(prefix&&!prefix.isFile())throw Error('저장 파일 경로가 변경됐습니다.');
  if(prefix&&prefix.size>=spec.bytes){await fs.unlink(partial);prefix=null;}
  const offset=prefix?.size??0;
  const accounted=entries.filter(entry=>{
   const {name}=entry;
   const hash=resumable.exec(name)?.[1]??(name.endsWith('.audio')?name.slice(0,-6):'');
   return entry.isFile()&&sha.test(hash)&&hash!==spec.sha256;
  });
  const used=(await Promise.all(accounted.map(entry=>fs.stat(path.join(folder,entry.name)).then(s=>s.size)))).reduce((a,b)=>a+b,0);
  if(used+spec.bytes>maxBytes)throw Error('오프라인 저장 한도를 넘었습니다.');
  const {bavail,bsize}=await fs.statfs(folder,{bigint:true});
  if(bavail*bsize<BigInt(spec.bytes-offset))throw Error('기기 저장 공간이 부족합니다.');
  const headers={Authorization:'Bearer '+secret,...(offset?{Range:'bytes='+offset+'-'}:{})};
  const response=await require('./connection-http.cjs').request(item,secret,item.url.replace(/\/$/,'')+expected,
    {headers,redirect:'error'},net.fetch.bind(net));
  if(![200,206].includes(response.status)||!response.body){await response.body?.cancel();throw Error('원본 다운로드 실패 ('+response.status+').');}
  const revision=response.headers.get('X-Content-SHA256'),append=response.status===206;
  if((revision!==null&&revision!==spec.sha256)||append&&(!offset||revision!==spec.sha256||
    response.headers.get('Content-Range')!==`bytes ${offset}-${spec.bytes-1}/${spec.bytes}`)){
   await response.body.cancel();throw Error('원본 버전 또는 이어받기 범위가 다릅니다.');
  }
  let bytes=append?offset:0,keep=revision===spec.sha256,published=false;
  const flags=constants.O_WRONLY|constants.O_CREAT|(constants.O_NOFOLLOW||0)|(append?constants.O_APPEND:constants.O_TRUNC);
  try {
   await pipeline(Readable.fromWeb(response.body),new Transform({transform(chunk,_encoding,next){
    bytes+=chunk.length;
    next(bytes>spec.bytes?Error('원본 크기가 변경됐습니다.'):null,chunk);
   }}),createWriteStream(partial,{flags,mode:0o600}));
   if(bytes!==spec.bytes)throw Error('다운로드가 중단됐습니다. 다시 연결하면 이어받습니다.');
   keep=false;
   const fd=await fs.open(partial,constants.O_RDWR|(constants.O_NOFOLLOW||0));
   try{
    const hashValue=crypto.createHash('sha256');
    for await(const chunk of fd.createReadStream({autoClose:false}))hashValue.update(chunk);
    if(hashValue.digest('hex')!==spec.sha256)throw Error('원본 해시 검증에 실패했습니다.');
    await fd.sync();
   }finally{await fd.close();}
   await fs.rename(partial,file);published=true;return {bytes,sha256:spec.sha256};
  }finally{
   if(!published&&(!keep||bytes>=spec.bytes))await fs.rm(partial,{force:true});
  }
 }
 async trim(item,secret,retained){
  if(!Array.isArray(retained)||retained.some(h=>!sha.test(h)))throw Error('저장 목록 식별 오류');
  const scope=this.scope(item,secret),folder=path.join(this.root,scope),keep=new Set(retained);
  return cacheWrite(this.locks,scope,async()=>{
   const entries=await cacheEntries(folder);
   await removeInterruptedWrites(folder,entries);
   for(const {name} of entries){
    const hash=resumable.exec(name)?.[1]??(name.endsWith('.audio')?name.slice(0,-6):'');
    if(sha.test(hash)&&!keep.has(hash)){const file=path.join(folder,name);await fs.unlink(file);this.verified.delete(file);}
   }
  });
 }
 async prune(item,secret,ids){
  const scope=this.scope(item,secret);
  if(!Array.isArray(ids)||ids.some(id=>typeof id!=='string'||!sha.test(id)))throw Error('정리할 저장 파일을 확인하세요.');
  return cacheWrite(this.locks,scope,async()=>{
   const folder=path.join(this.root,scope);
   await removeInterruptedWrites(folder,await cacheEntries(folder));
   for(const id of ids){
    const file=this.file(scope,id);
    await fs.rm(file,{force:true});await fs.rm(file+'.resume',{force:true});this.verified.delete(file);
   }
   return ids;
  });
 }
}
module.exports={CoreMedia};
