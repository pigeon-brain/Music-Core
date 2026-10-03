const MAX_CHARACTERS=16*1024*1024;
// Three UTF-8 bytes per UTF-16 code unit, plus a leading UTF-8 BOM. Preserve
// the existing accepted text size, including metadata written in Korean.
const MAX_BYTES=3*MAX_CHARACTERS+3;
async function discardResponse(response){
 try{await response.body?.cancel();}catch{}
}
async function readBoundedText(response,{maxCharacters=MAX_CHARACTERS,maxBytes=MAX_BYTES}={}){
 if(!Number.isSafeInteger(maxCharacters)||maxCharacters<0||!Number.isSafeInteger(maxBytes)||maxBytes<0)throw TypeError('Invalid response limits');
 const tooLarge=()=>Error('음악 서버 응답이 너무 큽니다.');
 const length=response.headers.get('content-length');
 if(length!==null&&/^\d+$/.test(length.trim())&&Number(length)>maxBytes){await discardResponse(response);throw tooLarge();}
 if(!response.body)return '';
 const reader=response.body.getReader(),decoder=new TextDecoder('utf-8'),parts=[],pending=[];
 let bytes=0,characters=0,pendingCharacters=0;
 const append=text=>{
  characters+=text.length;if(characters>maxCharacters)throw tooLarge();
  if(text){pending.push(text);pendingCharacters+=text.length;}
  // Avoid retaining a separate string/list entry for every tiny network chunk.
  if(pendingCharacters>=64*1024){parts.push(pending.join(''));pending.length=0;pendingCharacters=0;}
 };
 try{
  while(true){
   const {value,done}=await reader.read();if(done)break;
   bytes+=value.byteLength;if(bytes>maxBytes)throw tooLarge();
   append(decoder.decode(value,{stream:true}));
  }
  append(decoder.decode());
  if(pending.length)parts.push(pending.join(''));
  return parts.join('');
 }catch(error){try{await reader.cancel();}catch{}throw error;}
 finally{reader.releaseLock();}
}
module.exports={MAX_CHARACTERS,MAX_BYTES,readBoundedText,discardResponse};
