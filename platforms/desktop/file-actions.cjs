const {inspect:inspectArtwork,MAX_BYTES:MAX_ARTWORK_BYTES}=require('./original-artwork.cjs');
const fs=require('node:fs/promises'),path=require('node:path');
function relativeParts(value){
 if(typeof value!=='string'||value.length>4000||/[\x00-\x1f:]/.test(value))throw Error('파일 경로가 올바르지 않습니다.');
 const parts=value.replaceAll('\\','/').split('/');
 if(parts.some(p=>!p||p==='.'||p==='..'))throw Error('음악 폴더 밖의 경로는 열 수 없습니다.');
 return parts;
}
async function within(root,relative){
 const base=await fs.realpath(root),candidate=await fs.realpath(path.join(base,...relativeParts(relative)));
 const remainder=path.relative(base,candidate);
 if(!remainder||remainder.startsWith('..'+path.sep)||remainder==='..'||path.isAbsolute(remainder))throw Error('음악 폴더 밖의 경로는 열 수 없습니다.');
 if(!(await fs.stat(candidate)).isFile())throw Error('음악 파일을 찾을 수 없습니다.');
 return candidate;
}
class FileActions {
 constructor(directory,{dialog,shell,clipboard,nativeImage,ClipboardItem},window){this.file=path.join(directory,'file-locations.json');this.services={dialog,shell,clipboard,nativeImage,ClipboardItem};this.window=window;}
 async openLocated(candidate){
  const shell=this.services.shell;
  if(process.platform==='win32'||candidate.startsWith('\\\\')){
   const result=await shell.openPath(path.win32.dirname(candidate));
   if(result)throw Error('Windows 탐색기에서 원본 폴더를 열 수 없습니다. 파일 위치 연결을 확인하세요.');
  }else shell.showItemInFolder(candidate);
  return {opened:true,path:candidate};
 }
 async reveal(origin,body,local=false,choose=false){
  relativeParts(body.relative_path);
  if(typeof body.library_id!=='string'||body.library_id.length>100)throw Error('저장소가 올바르지 않습니다.');
  let mappings={};try{mappings=JSON.parse(await fs.readFile(this.file,'utf8'));}catch(error){if(error.code!=='ENOENT')throw Error('저장된 파일 위치 설정을 읽지 못했습니다.');}
  const key=JSON.stringify([origin,body.library_id]);let root=mappings[key];
  if(!choose&&local&&path.isAbsolute(body.root||''))root=body.root;
  if(root&&!choose){
   let candidate;
   try{candidate=await within(root,body.relative_path);}catch(error){if(local)throw error;}
   if(candidate)return this.openLocated(candidate);
  }
  if(!choose&&process.platform==='win32'&&typeof body.windows_root==='string'&&body.windows_root.startsWith('\\\\')&&!/[\x00-\x1f]/.test(body.windows_root)){
   let candidate;
   try{candidate=await within(body.windows_root,body.relative_path);}catch{/* The PC may mount the same library elsewhere. */}
   if(candidate)return this.openLocated(candidate);
  }
  const defaultPath=root||(process.platform==='win32'?body.windows_root:'');
  const choice=await this.services.dialog.showOpenDialog(this.window,{title:`${String(body.library_name||'음악').slice(0,100)} · 서버 저장소와 같은 음악 최상위 폴더 선택`,properties:['openDirectory'],...(defaultPath?{defaultPath}:{})});
  if(choice.canceled)return {cancelled:true};
  root=choice.filePaths[0];
  const candidate=await within(root,body.relative_path); // Validate before replacing a saved mapping.
  mappings[key]=root;await fs.mkdir(path.dirname(this.file),{recursive:true});
  const temp=this.file+'.tmp';await fs.writeFile(temp,JSON.stringify(mappings),{mode:0o600});await fs.rename(temp,this.file);
  if(choose)return {configured:true,path:candidate};
  return this.openLocated(candidate);
 }
 async share(body,open){
  if(typeof body.id!=='string'||!body.id||body.id.length>512||typeof body.filename!=='string'||body.filename.length>200||/[<>:"/\\|?*\x00-\x1f]/.test(body.filename))throw Error('파일 정보를 확인하세요.');
  if(this.sharing)throw Error('앞선 파일 저장을 처리 중입니다.');this.sharing=true;
  let partial;
  try{
   const selected=await this.services.dialog.showSaveDialog(this.window,{title:'공유할 원본 음원 저장',defaultPath:body.filename});
   if(selected.canceled||!selected.filePath)return {cancelled:true};
   const response=await open(),limit=512*1024*1024;
   if(!response.ok||!response.body)throw Error('원본 파일을 가져오지 못했습니다.');
   if(Number(response.headers.get('Content-Length'))>limit){await response.body.cancel();throw Error('파일 공유는 512MiB까지 지원합니다.');}
   partial=selected.filePath+'.'+require('node:crypto').randomUUID()+'.partial';let bytes=0;
   const {Readable,Transform}=require('node:stream'),{pipeline}=require('node:stream/promises');
   await pipeline(Readable.fromWeb(response.body),new Transform({transform(chunk,_encoding,next){bytes+=chunk.length;next(bytes>limit?Error('파일 공유는 512MiB까지 지원합니다.'):null,chunk);}}),require('node:fs').createWriteStream(partial,{flags:'wx'}));
   if(!bytes||Number(response.headers.get('Content-Length'))>0&&bytes!==Number(response.headers.get('Content-Length')))throw Error('음원 파일 다운로드가 완료되지 않았습니다.');
   await fs.rename(partial,selected.filePath);return {saved:true};
  }finally{if(partial)await fs.rm(partial,{force:true});this.sharing=false;}
 }
 async image(action,body){
  if(typeof body.content_base64!=='string'||body.content_base64.length>4*Math.ceil(MAX_ARTWORK_BYTES/3)||!/^[A-Za-z0-9+/]*={0,2}$/.test(body.content_base64))throw Error('사진 데이터가 올바르지 않습니다.');
  const bytes=Buffer.from(body.content_base64,'base64');if(bytes.length>MAX_ARTWORK_BYTES)throw Error('사진은 32MiB까지 지원합니다.');
  const suffix=body.mime==='image/jpeg'?'jpg':body.mime==='image/png'?'png':body.mime==='image/webp'?'webp':null;
  if(!suffix)throw Error('지원하지 않는 사진 형식입니다.');
  if(inspectArtwork(bytes,false,action==='save')?.mime!==body.mime)throw Error('사진을 읽을 수 없거나 크기가 너무 큽니다.');
  if(action==='copy'){
   const image=this.services.nativeImage.createFromBuffer(bytes),size=image.getSize();
   if(image.isEmpty()||size.width*size.height>20_000_000)throw Error('사진을 읽을 수 없거나 크기가 너무 큽니다.');
   await this.services.clipboard.write([new this.services.ClipboardItem({'image/png':new Blob([image.toPNG()],{type:'image/png'})})]);return {copied:true};
  }
  const name=String(body.name||'cover').replace(/[<>:"/\\|?*\x00-\x1f]/g,'_').slice(0,120).replace(/[. ]+$/,'')||'cover';
  const selected=await this.services.dialog.showSaveDialog(this.window,{title:'앨범 커버 저장',defaultPath:name+'.'+suffix,filters:[{name:'앨범 커버',extensions:[suffix]}]});
  if(selected.canceled||!selected.filePath)return {cancelled:true};
  const partial=selected.filePath+'.'+require('node:crypto').randomUUID()+'.partial';
  try{
   await fs.writeFile(partial,bytes,{flag:'wx'});
   await fs.rename(partial,selected.filePath);
  }finally{await fs.rm(partial,{force:true});}
  return {saved:true};
 }
}
module.exports={FileActions,relativeParts,within};
