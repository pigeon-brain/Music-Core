const fs=require('node:fs/promises'),path=require('node:path'),crypto=require('node:crypto');
const {createWriteStream}=require('node:fs'),{Readable,Transform}=require('node:stream'),{pipeline}=require('node:stream/promises');
const {requestURL}=require('./subsonic-client.cjs');
const sources=require('./source-client.cjs');
const hash=value=>crypto.createHash('sha256').update(String(value)).digest('hex');
class DirectMedia {
 constructor(directory){this.root=path.join(directory,'direct-media');this.downloads=new Map();this.locks=new Map();}
 folder(scope){return path.join(this.root,hash(scope));}
 file(scope,id){return path.join(this.folder(scope),hash(id)+'.audio');}
 async ticket(scope,id){try{await fs.access(this.file(scope,id));return '/subsonic-stream?id='+encodeURIComponent(id)+'&offline=1';}catch{return null;}}
 async download(item,secret,id,maxBytes,net,spec){
  if(item.kind!=='subsonic'&&!sources.kinds.has(item.kind))throw Error('외부 음악 서버를 선택하세요.');if(!Number.isSafeInteger(maxBytes)||maxBytes<1||maxBytes>32*1024**3)throw Error('저장 한도를 확인하세요.');
  const key=item.id+':'+id;if(this.downloads.has(key))return this.downloads.get(key);
  const work=(this.locks.get(item.id)||Promise.resolve()).then(()=>this.save(item,secret,id,maxBytes,net,spec)).finally(()=>this.downloads.delete(key));const settled=work.catch(()=>{});this.locks.set(item.id,settled);void settled.then(()=>{if(this.locks.get(item.id)===settled)this.locks.delete(item.id);});this.downloads.set(key,work);return work;
 }
 async save(item,secret,id,maxBytes,net,spec){
  const folder=this.folder(item.id),file=this.file(item.id,id);await fs.mkdir(folder,{recursive:true});
  try{return {bytes:(await fs.stat(file)).size};}catch{}
  const used=(await Promise.all((await fs.readdir(folder)).filter(n=>n.endsWith('.audio')).map(n=>fs.stat(path.join(folder,n)).then(s=>s.size)))).reduce((a,b)=>a+b,0);
  const remaining=maxBytes-used;if(remaining<=0)throw Error('오프라인 저장 한도를 넘었습니다.');
  const response=sources.kinds.has(item.kind)?await sources.media(item,secret,spec||sources.downloadDescriptor(item,id),{fetcher:net.fetch.bind(net)}):await require('./connection-http.cjs').request(item,secret,requestURL(item,secret,'download',{id}),{},net.fetch.bind(net));if(!response.ok||!response.body)throw Error('원본 다운로드 실패 ('+response.status+').');
  if(Number(response.headers.get('Content-Length'))>remaining){await response.body.cancel();throw Error('오프라인 저장 한도를 넘었습니다.');}
  const partial=file+'.'+crypto.randomUUID()+'.partial';let bytes=0;
  try{await pipeline(Readable.fromWeb(response.body),new Transform({transform(chunk,_encoding,next){bytes+=chunk.length;next(bytes>remaining?Error('오프라인 저장 한도를 넘었습니다.'):null,chunk);}}),createWriteStream(partial,{flags:'wx',mode:0o600}));const fd=await fs.open(partial,'r+');try{await fd.sync();}finally{await fd.close();}await fs.rename(partial,file);return {bytes};}
  finally{await fs.rm(partial,{force:true});}
 }
 async response(scope,id,request,net){return require('./file-stream.cjs').fileResponse(this.file(scope,id),request,net?.fetch.bind(net));}
 async trim(scope,retained){const folder=this.folder(scope),keep=new Set(retained.map(id=>hash(id)+'.audio'));let files;try{files=await fs.readdir(folder);}catch(e){if(e.code==='ENOENT')return;throw e;}for(const name of files)if(/^[a-f0-9]{64}\.audio$/.test(name)&&!keep.has(name))await fs.unlink(path.join(folder,name));}
}
module.exports={DirectMedia};
