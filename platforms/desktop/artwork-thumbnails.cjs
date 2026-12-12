const crypto=require('node:crypto');
const {originalArtwork,MAX_PIXELS}=require('./original-artwork.cjs');

const unsupported='MUSIC_LARGE_LOCAL_ARTWORK';

// Cache only artwork proofs and compressed thumbnails, never the encoded
// originals or full bitmaps. A content-based proof cannot outlive byte changes.
class ArtworkThumbnails {
 constructor(nativeImage){this.nativeImage=nativeImage;this.entries=new Map();this.proofs=new Set();this.bytes=0;}
 async select(candidates,size,signal){
  let limited;
  for await(const cover of candidates){
   let source;
   try{source=await originalArtwork(cover,signal,true);}
   catch(error){if(signal?.aborted)throw error;if(error.code===unsupported)limited=error;continue;}
   if(!source)continue;
   const hash=crypto.createHash('sha256').update(source.data).digest('hex'),key=hash+':'+size;
   const old=this.entries.get(key);
   if(old){this.entries.delete(key);this.entries.set(key,old);return {data:old,mime:'image/jpeg'};}
   if(!size&&this.proofs.has(hash))return source;
   let native;
   try{native=this.nativeImage.createFromBuffer(source.data);}catch{continue;}
   if(native.isEmpty())continue;
   const {width,height}=native.getSize();
   if(!Number.isSafeInteger(width)||!Number.isSafeInteger(height)||width<=0||height<=0||width*height>MAX_PIXELS)continue;
   this.proofs.delete(hash);this.proofs.add(hash);
   if(this.proofs.size>64)this.proofs.delete(this.proofs.values().next().value);
   if(!size)return source;
   const scale=Math.min(1,size/Math.max(width,height));
   const data=native.resize({width:Math.max(1,Math.round(width*scale)),height:Math.max(1,Math.round(height*scale)),quality:'good'}).toJPEG(85);
   if(!data.length)return null;
   if(data.length<=4*1024*1024){
    this.entries.set(key,data);this.bytes+=data.length;
    while(this.entries.size>32||this.bytes>4*1024*1024){const [id,buffer]=this.entries.entries().next().value;this.entries.delete(id);this.bytes-=buffer.length;}
   }
   return {data,mime:'image/jpeg'};
  }
  if(limited)throw limited;
  return null;
 }
 clear(){this.entries.clear();this.proofs.clear();this.bytes=0;}
}
module.exports={ArtworkThumbnails,unsupported};
