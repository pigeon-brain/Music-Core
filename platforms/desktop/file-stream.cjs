const fs=require('node:fs'),path=require('node:path');
const {Readable}=require('node:stream');
const {pathToFileURL}=require('node:url');
const types={'.flac':'audio/flac','.mp3':'audio/mpeg','.m4a':'audio/mp4','.mp4':'audio/mp4','.ogg':'audio/ogg','.opus':'audio/ogg','.wav':'audio/wav','.aif':'audio/aiff','.aiff':'audio/aiff'};
/** Call only after resolving a library asset or an account-scoped offline file. */
async function fileResponse(file,request,nativeFetch){
 if(!['GET','HEAD'].includes(request.method))return new Response(null,{status:405,headers:{Allow:'GET, HEAD'}});
 const stat=await fs.promises.stat(file);if(!stat.isFile())return new Response(null,{status:404});
 const size=stat.size,etag=`"${size.toString(16)}-${Math.trunc(stat.mtimeMs).toString(16)}"`;
 const headers=new Headers({'Accept-Ranges':'bytes','Content-Type':types[path.extname(file).toLowerCase()]||'application/octet-stream',
  'Content-Length':String(size),'Last-Modified':stat.mtime.toUTCString(),ETag:etag,'Cache-Control':'no-store'});
 let start=0,end=size-1,status=200;
 const range=request.headers.get('range'),condition=request.headers.get('if-range');
 if(range&&(!condition||condition===etag||condition===headers.get('Last-Modified'))){
  const match=/^bytes=(\d*)-(\d*)$/.exec(range.trim());
  if(!match||(!match[1]&&!match[2]))return unsatisfied(size);
  if(match[1]){start=Number(match[1]);end=match[2]?Math.min(Number(match[2]),end):end;}
  else {const suffix=Number(match[2]);if(!Number.isSafeInteger(suffix)||suffix<=0)return unsatisfied(size);start=Math.max(0,size-suffix);}
  if(!Number.isSafeInteger(start)||!Number.isSafeInteger(end)||start>end||start>=size)return unsatisfied(size);
  status=206;headers.set('Content-Range',`bytes ${start}-${end}/${size}`);headers.set('Content-Length',String(end-start+1));
 }
 if(request.method==='HEAD'||size===0)return new Response(null,{status,headers});
 // Chromium's file loader honors Range but omits HTTP range/length headers.
 // Preserve its native stream and supply the headers the media demuxer needs.
 if(nativeFetch){
  const source=await nativeFetch(pathToFileURL(file).href,{headers:status===206?{Range:`bytes=${start}-${end}`}:{},signal:request.signal});
  return new Response(source.body,{status,headers});
 }
 const stream=fs.createReadStream(file,{start,end,highWaterMark:64*1024,signal:request.signal});
 // Both queues count bytes. A default Web strategy counts chunks and can turn
 // a 64 KiB Readable watermark into tens of thousands of queued chunks.
 const body=Readable.toWeb(stream,{strategy:{highWaterMark:64*1024,size:chunk=>chunk.byteLength}});
 return new Response(body,{status,headers});
}
function unsatisfied(size){return new Response(null,{status:416,headers:{'Content-Range':`bytes */${size}`,'Content-Length':'0'}});}
module.exports={fileResponse};
