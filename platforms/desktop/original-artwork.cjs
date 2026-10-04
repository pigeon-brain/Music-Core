const fs=require('node:fs/promises');
const {fileURLToPath}=require('node:url');
const MAX_BYTES=32*1024*1024,MAX_PIXELS=20_000_000;

// Read dimensions from encoded headers; displaying an original must never
// create a native bitmap or re-encode/copy its pixels into the thumbnail cache.
function inspect(data){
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
 return width>0&&height>0&&width*height<=MAX_PIXELS?{mime,width,height}:null;
}
async function originalArtwork(cover,signal){
 signal?.throwIfAborted();let data;
 if(cover.url){
  const file=await fs.open(fileURLToPath(cover.url),'r');
  try{
   const stat=await file.stat();if(!stat.isFile()||stat.size<1||stat.size>MAX_BYTES)return null;
   data=Buffer.allocUnsafe(stat.size);let offset=0;
   while(offset<data.length){signal?.throwIfAborted();const read=await file.read(data,offset,data.length-offset,offset);if(!read.bytesRead)break;offset+=read.bytesRead;}
   // Reject a changing file rather than allocating beyond the byte limit.
   if(offset!==data.length||(await file.read(Buffer.alloc(1),0,1,offset)).bytesRead)return null;
  }finally{await file.close();}
 }else{
  if(!cover.data?.byteLength||cover.data.byteLength>MAX_BYTES)return null;
  data=Buffer.from(cover.data.buffer,cover.data.byteOffset,cover.data.byteLength);
 }
 signal?.throwIfAborted();const info=inspect(data);return info?{data,mime:info.mime}:null;
}
module.exports={originalArtwork,inspect,MAX_BYTES,MAX_PIXELS};
