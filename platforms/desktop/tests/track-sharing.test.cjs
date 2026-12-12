const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {FileActions}=require('../file-actions.cjs');
test('original export streams into selected file and removes incomplete partials',async t=>{
 const base=await fs.realpath(os.tmpdir()),dir=await fs.mkdtemp(path.join(base,'musiccore-file-share-'));t.after(async()=>{assert.equal(path.dirname(dir),base);await fs.rm(dir,{recursive:true,force:true});});
 const target=path.join(dir,'song.flac'),files=new FileActions(dir,{dialog:{showSaveDialog:async()=>({canceled:false,filePath:target})}},null);
 assert.deepEqual(await files.share({id:'song',filename:'song.flac'},async()=>new Response(new Uint8Array([1,2,3]),{headers:{'Content-Length':'3'}})),{saved:true});assert.deepEqual([...await fs.readFile(target)],[1,2,3]);
 await assert.rejects(files.share({id:'song',filename:'song.flac'},async()=>new Response('short',{headers:{'Content-Length':'10'}})),/완료/);assert.deepEqual(await fs.readdir(dir),['song.flac']);assert.deepEqual([...await fs.readFile(target)],[1,2,3]);
 await assert.rejects(files.share({id:'song',filename:'song.flac'},async()=>new Response('x',{headers:{'Content-Length':String(513*1024*1024)}})),/512MiB/);assert.deepEqual(await fs.readdir(dir),['song.flac']);
});
test('cancel never requests media and illegal file name fails before picker',async()=>{
 let calls=0;const files=new FileActions('.', {dialog:{showSaveDialog:async()=>({canceled:true})}},null);
 assert.deepEqual(await files.share({id:'song',filename:'track.flac'},async()=>{calls++;}),{cancelled:true});assert.equal(calls,0);
 await assert.rejects(files.share({id:'song',filename:'../secret'},async()=>{}),/파일 정보/);
});
