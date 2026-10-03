const crypto=require('node:crypto');
const fs=require('node:fs/promises');
const {fileURLToPath}=require('node:url');

// Album tracks often share one folder.jpg. Cache only the small encoded result,
// never the native image/original pixels, and do not decode each track's copy.
class ArtworkThumbnails {
 constructor(nativeImage){this.nativeImage=nativeImage;this.entries=new Map();this.bytes=0;}
 async get(cover,size){
  let file,key;
  if(cover.url){file=fileURLToPath(cover.url);const stat=await fs.stat(file);key=`${file}:${stat.size}:${stat.mtimeMs}:${size}`;}
  else key=`${crypto.createHash('sha256').update(cover.data).digest('hex')}:${size}`;
  const old=this.entries.get(key);
  if(old){this.entries.delete(key);this.entries.set(key,old);return old;}
  const original=file?this.nativeImage.createFromPath(file):this.nativeImage.createFromBuffer(Buffer.from(cover.data));
  if(original.isEmpty())return null;
  const bounds=original.getSize(),scale=Math.min(1,size/Math.max(bounds.width,bounds.height));
  const result=original.resize({width:Math.max(1,Math.round(bounds.width*scale)),height:Math.max(1,Math.round(bounds.height*scale)),quality:'good'}).toJPEG(85);
  if(result.length<=4*1024*1024){this.entries.set(key,result);this.bytes+=result.length;
   while(this.entries.size>32||this.bytes>4*1024*1024){const [id,data]=this.entries.entries().next().value;this.entries.delete(id);this.bytes-=data.length;}
  }
  return result;
 }
 clear(){this.entries.clear();this.bytes=0;}
}
module.exports={ArtworkThumbnails};
