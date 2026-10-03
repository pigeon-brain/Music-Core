const {test}=require('node:test');const assert=require('node:assert/strict');
const {ArtworkThumbnails}=require('../artwork-thumbnails.cjs');
test('shared original bytes decode once per size, bounded cache stores only JPEG',async()=>{
 let decodes=0;const bounds=[];
 const native={createFromBuffer(){decodes++;return {isEmpty:()=>false,getSize:()=>({width:1600,height:800}),resize(size){bounds.push(size);return {toJPEG:()=>Buffer.alloc(180000)}}};}};
 const cache=new ArtworkThumbnails(native),cover={data:Buffer.from('album')};
 for(let n=0;n<20;n++)await cache.get(cover,384);
 assert.equal(decodes,1);assert.equal(bounds[0].width,384);assert.equal(bounds[0].height,192);
 await cache.get(cover,960);assert.equal(decodes,2);
 for(let n=0;n<100;n++)await cache.get({data:Buffer.from('other'+n)},384);
 assert.ok(cache.bytes<=4*1024*1024);assert.ok(cache.entries.size<=32);
 cache.clear();assert.equal(cache.bytes,0);
});
