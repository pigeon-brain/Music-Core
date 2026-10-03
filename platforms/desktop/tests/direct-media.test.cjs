const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {DirectMedia}=require('../direct-media.cjs');
test('streamed offline media enforces a shared disk budget, isolates accounts and cleans failed partial files',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-offline-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const adapter=new DirectMedia(root),item={id:'A',kind:'subsonic',url:'https://example.test',username:'user',auth:'password'};
 let calls=0;const net={fetch:async()=>{calls++;return new Response(new ReadableStream({start(c){for(let i=0;i<4;i++)c.enqueue(new Uint8Array(16));c.close();}}));}};
 assert.equal((await adapter.download(item,'secret','one',100,net)).bytes,64);assert.equal((await fs.stat(adapter.file('A','one'))).size,64);
 assert.equal((await adapter.download(item,'secret','one',100,net)).bytes,64);assert.equal(calls,1);
 await assert.rejects(adapter.download(item,'secret','two',100,net),/한도/);assert.equal((await fs.readdir(adapter.folder('A'))).length,1);
 assert.equal(await adapter.ticket('B','one'),null);assert.match(await adapter.ticket('A','one'),/offline=1/);
 await adapter.trim('A',[]);assert.equal(await adapter.ticket('A','one'),null);
});
