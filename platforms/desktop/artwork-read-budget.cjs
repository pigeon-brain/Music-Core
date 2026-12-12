const busy='MUSIC_LOCAL_ARTWORK_BUSY';
const chunkSize=64*1024;
const readTimeout=15000;

class ArtworkReadBudget {
 constructor(){this.active=false;this.pending=[];}
 async acquire(signal){
  signal.throwIfAborted();
  if(this.active){
   if(this.pending.length>=32)throw Object.assign(Error('앨범 커버 요청이 많습니다.'),{code:busy});
   await new Promise((resolve,reject)=>{
    const wait=()=>{
     signal.removeEventListener('abort',abort);
     resolve();
    };
    const abort=()=>{
     const index=this.pending.indexOf(wait);
     if(index>=0)this.pending.splice(index,1);
     reject(signal.reason);
    };
    this.pending.push(wait);
    signal.addEventListener('abort',abort,{once:true});
   });
  }else this.active=true;
  let released=false;
  return ()=>{
   if(released)return;
   released=true;
   const next=this.pending.shift();
   if(next)next();
   else this.active=false;
  };
 }
}

function artworkResponse(image,cacheControl,signal,stillActive,release,head=false){
 const headers={
  'Content-Type':image.mime,'Content-Length':String(image.data.length),
  'Cache-Control':cacheControl,'X-Content-Type-Options':'nosniff',
 };
 if(head){release();return new Response(null,{headers});}
 let data=image.data,offset=0,timer;
 const finish=()=>{
  data=null;
  clearTimeout(timer);
  signal.removeEventListener('abort',abort);
  release();
 };
 let controller;
 const abort=()=>{
  if(!data)return;
  finish();
  controller.error(signal.reason||new DOMException('Aborted','AbortError'));
 };
 const stream=new ReadableStream({
  start(value){
   controller=value;
   if(signal.aborted){abort();return;}
   signal.addEventListener('abort',abort,{once:true});
   timer=setTimeout(abort,readTimeout);
   timer.unref?.();
  },
  pull(value){
   if(!stillActive()||signal.aborted){abort();return;}
   const end=Math.min(offset+chunkSize,data.length);
   // Release the full source when the last bounded chunk leaves this stream.
   value.enqueue(Uint8Array.from(data.subarray(offset,end)));
   offset=end;
   if(offset===data.length){value.close();finish();}
  },
  cancel:finish,
 },{highWaterMark:0});
 return new Response(stream,{headers});
}
module.exports={ArtworkReadBudget,artworkResponse,busy};
