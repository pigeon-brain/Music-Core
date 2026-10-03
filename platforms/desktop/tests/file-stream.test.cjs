const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {fileResponse}=require('../file-stream.cjs');
test('local media serves exact seek ranges, suffixes, HEAD and invalid ranges',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-range-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const file=path.join(dir,'track.flac'),data=Buffer.from('0123456789');fs.writeFileSync(file,data);
 const request=(headers={},method='GET')=>new Request('https://player.test/stream',{headers,method});
 for(const [range,expected,contentRange] of [['bytes=2-5','2345','bytes 2-5/10'],['bytes=7-','789','bytes 7-9/10'],['bytes=-3','789','bytes 7-9/10'],['bytes=8-100','89','bytes 8-9/10']]){
  const r=await fileResponse(file,request({Range:range}));assert.equal(r.status,206);assert.equal(r.headers.get('Content-Range'),contentRange);assert.equal(Number(r.headers.get('Content-Length')),expected.length);assert.equal(await r.text(),expected);
 }
 for(const range of ['bytes=10-','bytes=-0','bytes=4-2','bytes=','bytes=0-1,4-5'])assert.equal((await fileResponse(file,request({Range:range}))).status,416);
 const head=await fileResponse(file,request({},'HEAD'));assert.equal(head.headers.get('Content-Length'),'10');assert.equal(head.body,null);
 const full=await fileResponse(file,request({Range:'bytes=1-2','If-Range':'"stale"'}));assert.equal(full.status,200);assert.equal(await full.text(),'0123456789');
});
test('stalled consumers do not read the entire file and cancellation closes the file',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-range-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const file=path.join(dir,'large.flac'),fd=fs.openSync(file,'w');fs.ftruncateSync(fd,64*1024*1024);fs.closeSync(fd);
 const original=fs.createReadStream;let stream;
 t.mock.method(fs,'createReadStream',(...args)=>(stream=original(...args)));
 const response=await fileResponse(file,new Request('https://player.test/stream'));
 await new Promise(r=>setTimeout(r,80));assert.ok(stream.bytesRead<=192*1024,`read ${stream.bytesRead}`);
 await response.body.cancel();await new Promise(r=>stream.closed?r():stream.once('close',r));assert.equal(stream.closed,true);
});
