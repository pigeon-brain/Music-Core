const fs=require('node:fs/promises'),{constants}=require('node:fs'),path=require('node:path');
const {StringDecoder}=require('node:string_decoder');
const TEXT_LIMIT='MUSIC_CORE_TEXT_LIMIT';
// Use Node's UTF-8 decoder, including split sequences and replacement characters.
// The limit matches String.length in the previous reader, not UTF-8 byte length.
async function readBoundedFileText(file,root,maxChars){
 const resolved=await fs.realpath(file),relative=path.relative(root,resolved);
 if(relative==='..'||relative.startsWith('..'+path.sep)||path.isAbsolute(relative))throw Error('등록된 음악 폴더 밖의 파일입니다.');
 const handle=await fs.open(resolved,constants.O_RDONLY|constants.O_NONBLOCK);
 try{
  if(!(await handle.stat()).isFile())throw Error('일반 파일만 읽을 수 있습니다.');
  const buffer=Buffer.allocUnsafe(64*1024),decoder=new StringDecoder('utf8'),chunks=[];let chars=0;
  const append=text=>{chars+=text.length;if(chars>maxChars){const error=Error('가사 파일이 너무 큽니다.');error.code=TEXT_LIMIT;throw error;}chunks.push(text);};
  for(;;){const {bytesRead}=await handle.read(buffer,0,buffer.length,null);if(!bytesRead)break;append(decoder.write(buffer.subarray(0,bytesRead)));}
  append(decoder.end());return chunks.join('');
 }finally{await handle.close();}
}
module.exports={readBoundedFileText,TEXT_LIMIT};
