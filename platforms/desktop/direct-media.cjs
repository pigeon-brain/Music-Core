const fs=require('node:fs/promises'),path=require('node:path'),crypto=require('node:crypto');
const {createWriteStream}=require('node:fs'),{Readable,Transform}=require('node:stream'),{pipeline}=require('node:stream/promises');
const {requestURL}=require('./subsonic-client.cjs');
const {cacheWrite,cacheEntries,removeInterruptedWrites}=require('./offline-cache-files.cjs');
const sources=require('./source-client.cjs');
const hash=value=>crypto.createHash('sha256').update(String(value)).digest('hex');
class DirectMedia {
 constructor(directory){this.root=path.join(directory,'direct-media');this.downloads=new Map();this.locks=new Map();}
 folder(scope){return path.join(this.root,hash(scope));}
 file(scope,id){return path.join(this.folder(scope),hash(id)+'.audio');}
 async ticket(scope,id,expectedBytes){
  const file=this.file(scope,id);
  try{
   if(expectedBytes===undefined)await fs.access(file);
   else{
    const stat=await fs.lstat(file);
    if(!stat.isFile()||stat.size<=0||stat.size!==expectedBytes)return null;
   }
   return '/subsonic-stream?id='+encodeURIComponent(id)+'&offline=1';
  }catch(error){if(expectedBytes===undefined||error.code==='ENOENT')return null;throw error;}
 }
 async download(item,secret,id,maxBytes,net,spec,{cacheKey=id,expectedBytes}={}){
  if(item.kind!=='subsonic'&&!sources.kinds.has(item.kind))throw Error('외부 음악 서버를 선택하세요.');if(!Number.isSafeInteger(maxBytes)||maxBytes<1||maxBytes>32*1024**3)throw Error('저장 한도를 확인하세요.');
  if(cacheKey!==id&&(typeof cacheKey!=='string'||!/^direct-original:[a-f0-9]{64}$/.test(cacheKey)))throw Error('저장 원본 버전을 확인하세요.');
  if(expectedBytes!==undefined&&(!Number.isSafeInteger(expectedBytes)||expectedBytes<=0))throw Error('저장 원본 크기를 확인하세요.');
  const active=this.downloads.get(item.id)||new Map();
  if(active.has(cacheKey))return active.get(cacheKey);
  const work=cacheWrite(this.locks,item.id,()=>this.save(item,secret,id,maxBytes,net,spec,cacheKey,expectedBytes)
   .finally(()=>{
    active.delete(cacheKey);
    if(!active.size&&this.downloads.get(item.id)===active)this.downloads.delete(item.id);
   }));
  active.set(cacheKey,work);
  this.downloads.set(item.id,active);
  return work;
 }
 async save(item,secret,id,maxBytes,net,spec,cacheKey,expectedBytes){
  const folder=this.folder(item.id),file=this.file(item.id,cacheKey);await fs.mkdir(folder,{recursive:true});
  try{const stat=await fs.lstat(file),bytes=stat.size;if(stat.isFile()&&bytes>0&&(expectedBytes===undefined||bytes===expectedBytes))return {bytes};}catch{}
  const entries=await cacheEntries(folder);
  await removeInterruptedWrites(folder,entries);
  const used=(await Promise.all(entries.filter(entry=>entry.name.endsWith('.audio')&&entry.name!==path.basename(file))
   .map(entry=>fs.stat(path.join(folder,entry.name)).then(s=>s.size)))).reduce((a,b)=>a+b,0);
  const remaining=maxBytes-used;if(remaining<=0||(expectedBytes!==undefined&&expectedBytes>remaining))throw Error('오프라인 저장 한도를 넘었습니다.');
  const fetcher=net.fetch.bind(net);
  const originalItem={...item,transport:{...item.transport,headers:(item.transport?.headers||[]).filter(row=>!['cache-control','pragma'].includes(row.name.toLowerCase()))}};
  const response=sources.kinds.has(item.kind)
   ?await sources.media(item,secret,spec||sources.downloadDescriptor(item,id),{fetcher,cache:'no-store'})
   :await require('./connection-http.cjs').request(originalItem,secret,requestURL(item,secret,'download',{id,format:'raw'}),
     {cache:'no-store',headers:{'Cache-Control':'no-cache, no-store','Pragma':'no-cache'}},fetcher);
  const errorDocument=/^(?:text\/(?:html|xml)|application\/(?:json|xml))(?:;|$)/i.test(response.headers.get('content-type')||'');
  if(response.status!==200||!response.body||errorDocument){
   await response.body?.cancel();
   throw Error(response.status===200?'서버가 원본 대신 오류 문서를 보냈습니다.':'원본 다운로드 실패 ('+response.status+').');
  }
  if(Number(response.headers.get('Content-Length'))>remaining){await response.body.cancel();throw Error('오프라인 저장 한도를 넘었습니다.');}
  const partial=file+'.'+crypto.randomUUID()+'.partial';let bytes=0;
  try{
   await pipeline(Readable.fromWeb(response.body),new Transform({transform(chunk,_encoding,next){
    bytes+=chunk.length;
    if(bytes>remaining)return next(Error('오프라인 저장 한도를 넘었습니다.'));
    if(expectedBytes!==undefined&&bytes>expectedBytes)return next(Error('서버가 알려 준 원본 크기와 받은 파일이 다릅니다.'));
    next(null,chunk);
   }}),createWriteStream(partial,{flags:'wx',mode:0o600}));
   if(!bytes||(expectedBytes!==undefined&&bytes!==expectedBytes))throw Error('서버가 알려 준 원본 크기와 받은 파일이 다릅니다.');
   const fd=await fs.open(partial,'r+');try{await fd.sync();}finally{await fd.close();}await fs.rename(partial,file);return {bytes};
  }
  finally{await fs.rm(partial,{force:true});}
 }
 async response(scope,id,request,net){return require('./file-stream.cjs').fileResponse(this.file(scope,id),request,net?.fetch.bind(net));}
 async prune(scope,ids){
  if(!Array.isArray(ids)||ids.some(id=>typeof id!=='string'||!id||id.length>4096))throw Error('정리할 저장 파일을 확인하세요.');
  // Later requests must run after cleanup even if the same key is still writing.
  this.downloads.delete(scope);
  return cacheWrite(this.locks,scope,async()=>{
   const folder=this.folder(scope);
   await removeInterruptedWrites(folder,await cacheEntries(folder));
   for(const id of ids)await fs.rm(this.file(scope,id),{force:true});
   return ids;
  });
 }
 async trim(scope,retained){
  const folder=this.folder(scope),keep=new Set(retained.map(id=>hash(id)+'.audio'));
  this.downloads.delete(scope);
  return cacheWrite(this.locks,scope,async()=>{
   const entries=await cacheEntries(folder);
   await removeInterruptedWrites(folder,entries);
   for(const {name} of entries)if(/^[a-f0-9]{64}\.audio$/.test(name)&&!keep.has(name))await fs.unlink(path.join(folder,name));
  });
 }
}
module.exports={DirectMedia};
