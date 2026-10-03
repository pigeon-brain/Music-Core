const {Worker}=require('node:worker_threads');
const path=require('node:path');
/** One parser at a time; release its module graph and V8 heap after a scan/artwork burst. */
class MetadataReader {
 constructor(){this.queue=[];this.current=null;this.worker=null;this.next=0;this.closed=false;}
 read(file,cover=false){
  if(this.closed)return Promise.reject(Error('Metadata reader closed'));
  clearTimeout(this.idle);
  return new Promise((resolve,reject)=>{this.queue.push({id:++this.next,file,cover,resolve,reject});this.pump();});
 }
 pump(){
  if(this.current||!this.queue.length)return;
  if(!this.worker){
   const worker=this.worker=new Worker(path.join(__dirname,'metadata-worker.cjs'));
   worker.on('message',reply=>{
    if(this.worker!==worker||reply.id!==this.current?.id)return;
    const task=this.current;this.current=null;
    if(reply.error)task.reject(Error(reply.error));else task.resolve(reply.value);
    if(this.queue.length)this.pump();
    else this.idle=setTimeout(()=>{if(this.worker===worker&&!this.current){this.worker=null;void worker.terminate();}},1000);
   });
   const failed=error=>{if(this.worker!==worker)return;this.worker=null;this.current?.reject(error);this.current=null;for(const task of this.queue.splice(0))task.reject(error);void worker.terminate();};
   worker.on('error',failed);worker.on('exit',code=>{if(this.worker===worker)failed(Error(`Metadata worker exited (${code})`));});
  }
  this.current=this.queue.shift();const {id,file,cover}=this.current;
  this.worker.postMessage({id,file,cover});
 }
 close(){this.closed=true;clearTimeout(this.idle);const error=Error('Metadata reader closed');this.current?.reject(error);this.current=null;for(const task of this.queue.splice(0))task.reject(error);const worker=this.worker;this.worker=null;if(worker)void worker.terminate();}
}
module.exports={MetadataReader};
