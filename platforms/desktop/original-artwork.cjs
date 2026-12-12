const fs=require('node:fs/promises');
const {constants}=require('node:fs');
const {relative}=require('node:path');
const {fileURLToPath}=require('node:url');
const MAX_BYTES=32*1024*1024,MAX_PIXELS=20_000_000;

// Read dimensions from encoded headers; displaying an original must never
// create a native bitmap or re-encode/copy its pixels into the thumbnail cache.
function inspect(data,reportLimited=false,allowLargeJPEG=false){
 let mime,width,height;
 if(data.length>=24&&data.subarray(0,8).equals(Buffer.from([137,80,78,71,13,10,26,10]))&&data.toString('ascii',12,16)==='IHDR'){
  mime='image/png';width=data.readUInt32BE(16);height=data.readUInt32BE(20);
 }else if(data.length>=12&&data[0]===255&&data[1]===216){
  mime='image/jpeg';let offset=2;
  while(offset<data.length){
   if(data[offset++]!==255)return null;
   while(offset<data.length&&data[offset]===255)offset++;
   const marker=data[offset++];if(marker===217||marker===218)break;
   if(marker===1||marker>=208&&marker<=215)continue;
   if(offset+2>data.length)return null;
   const length=data.readUInt16BE(offset);if(length<2||offset+length>data.length)return null;
   if([192,193,194,195,197,198,199,201,202,203,205,206,207].includes(marker)){
    if(length<8)return null;height=data.readUInt16BE(offset+3);width=data.readUInt16BE(offset+5);break;
   }
   offset+=length;
  }
 }else if(data.length>=30&&data.toString('ascii',0,4)==='RIFF'&&data.toString('ascii',8,12)==='WEBP'){
  mime='image/webp';const kind=data.toString('ascii',12,16);
  if(kind==='VP8X'){width=1+data.readUIntLE(24,3);height=1+data.readUIntLE(27,3);}
  else if(kind==='VP8 '&&data[23]===157&&data[24]===1&&data[25]===42){width=data.readUInt16LE(26)&16383;height=data.readUInt16LE(28)&16383;}
  else if(kind==='VP8L'&&data[20]===47){const bits=data.readUInt32LE(21);width=1+(bits&16383);height=1+((bits>>>14)&16383);}
 }
 if(width>0&&height>0&&width*height<=MAX_PIXELS)return {mime,width,height};
 if(allowLargeJPEG&&mime==='image/jpeg'&&width>0&&height>0&&width<=13_000&&height<=13_000&&
    width*height<=120_000_000&&data.at(-2)===255&&data.at(-1)===217)return {mime,width,height};
 if(reportLimited&&mime==='image/jpeg'&&width*height>MAX_PIXELS){
  throw Object.assign(Error('로컬 파일 연결에서는 고해상도 JPEG를 지원하지 않습니다.'),{code:'MUSIC_LARGE_LOCAL_ARTWORK'});
 }
 return null;
}
function sameFile(left,right){
 return left.isFile()&&right.isFile()&&left.dev===right.dev&&left.ino===right.ino&&
  left.size===right.size&&left.mtimeNs===right.mtimeNs&&left.ctimeNs===right.ctimeNs;
}
async function originalArtwork(cover,signal,reportLimited=false){
 signal?.throwIfAborted();let data;
 if(cover.url){
  const path=fileURLToPath(cover.url),expected=await fs.lstat(path,{bigint:true});
  if(!expected.isFile()||expected.size<1n||expected.size>BigInt(MAX_BYTES)||relative(path,await fs.realpath(path))!=='')return null;
  const file=await fs.open(path,constants.O_RDONLY|(constants.O_NONBLOCK||0)|(constants.O_NOFOLLOW||0));
  try{
   const before=await file.stat({bigint:true});
   if(!sameFile(before,expected)||relative(path,await fs.realpath(path))!=='')return null;
   data=Buffer.allocUnsafe(Number(before.size));let offset=0;
   while(offset<data.length){
    signal?.throwIfAborted();
    const read=await file.read(data,offset,Math.min(64*1024,data.length-offset),offset);
    if(!read.bytesRead)return null;
    offset+=read.bytesRead;
   }
   if(!sameFile(before,await file.stat({bigint:true}))||
      !sameFile(before,await fs.lstat(path,{bigint:true}))||relative(path,await fs.realpath(path))!=='')return null;
  }finally{await file.close();}
 }else{
  if(!cover.data?.byteLength||cover.data.byteLength>MAX_BYTES)return null;
  data=Buffer.from(cover.data.buffer,cover.data.byteOffset,cover.data.byteLength);
 }
 signal?.throwIfAborted();const info=inspect(data,reportLimited);return info?{data,mime:info.mime}:null;
}
module.exports={originalArtwork,inspect,MAX_BYTES,MAX_PIXELS};
