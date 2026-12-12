const {test}=require('node:test');const assert=require('node:assert/strict');
const {ArtworkThumbnails}=require('../artwork-thumbnails.cjs');
function pngHeader(width,height,revision=0){
 const bytes=Buffer.from('89504e470d0a1a0a0000000d4948445200000000000000000000','hex');
 bytes.writeUInt32BE(width,16);bytes.writeUInt32BE(height,20);bytes[24]=revision;return bytes;
}
test('shared original bytes decode once per size, bounded cache stores only JPEG',async()=>{
 let decodes=0;const bounds=[];
 const native={createFromBuffer(){decodes++;return {isEmpty:()=>false,getSize:()=>({width:1600,height:800}),resize(size){bounds.push(size);return {toJPEG:()=>Buffer.alloc(180000)}}};}};
 const cache=new ArtworkThumbnails(native),cover={data:pngHeader(1600,800)};
 for(let n=0;n<20;n++)await cache.select([cover],384);
 assert.equal(decodes,1);assert.equal(bounds[0].width,384);assert.equal(bounds[0].height,192);
 await cache.select([cover],960);assert.equal(decodes,2);
 for(let n=0;n<100;n++)await cache.select([{data:pngHeader(1600,800,n)}],384);
 assert.ok(cache.bytes<=4*1024*1024);assert.ok(cache.entries.size<=32);
 cache.clear();assert.equal(cache.bytes,0);
});

test('oversized originals never enter the full bitmap decoder',async()=>{
 const cache=new ArtworkThumbnails({createFromBuffer(){throw Error('must not decode oversized image');}});
 assert.equal(await cache.select([{data:pngHeader(6000,6000)}],384),null);
});

test('artwork admission bounds queued requests and removes cancelled waiters',async()=>{
 const {ArtworkReadBudget,busy}=require('../artwork-read-budget.cjs');
 const budget=new ArtworkReadBudget(),first=await budget.acquire(new AbortController().signal);
 const controller=new AbortController();
 const cancelled=assert.rejects(budget.acquire(controller.signal),{name:'AbortError'});
 const waiters=Array.from({length:31},()=>budget.acquire(new AbortController().signal).then(release=>release()));
 await assert.rejects(budget.acquire(new AbortController().signal),{code:busy});
 controller.abort();await cancelled;
 const replacement=budget.acquire(new AbortController().signal).then(release=>release());
 first();
 await Promise.all([...waiters,replacement]);
});
