const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {LocalFiles}=require('../local-files.cjs');
async function fixture(t){
 const base=await fs.mkdtemp(path.join(os.tmpdir(),'music-lyrics-')),music=path.join(base,'music');await fs.mkdir(music);
 const file=path.join(music,'song.wav');await fs.writeFile(file,'indexed audio');
 const adapter=new LocalFiles(base),item={id:'scope',url:music};
 adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)').run(item.id,'song',file,0,0,'seen','album','artist','song','{}');
 t.after(async()=>{adapter.close();await fs.rm(base,{recursive:true,force:true});});
 const lyrics=async()=> (await adapter.request(item,'getLyricsBySongId',{id:'song'})).data.lyricsList.structuredLyrics[0];
 return {base,music,file,lyrics};
}
test('local lyrics stream UTF-8 without a whole-file read and preserve timestamp parsing',async t=>{
 const f=await fixture(t),padding='a'.repeat(65535),text=padding+'한😀\n[00:01.20][00:02.30]노래\n';
 await fs.writeFile(f.file.replace('.wav','.lrc'),text);
 const original=fs.readFile;fs.readFile=async()=>{throw Error('Whole-file reads are forbidden for lyrics');};t.after(()=>{fs.readFile=original;});
 const result=await f.lyrics();assert.equal(result.synced,true);
 assert.deepEqual(result.line,[{value:padding+'한😀'},{start:1200,value:'노래'},{start:2300,value:'노래'}]);
});
test('oversized sidecars stop reading early and always close their descriptor',async t=>{
 const f=await fixture(t),file=f.file.replace('.wav','.lrc'),writer=await fs.open(file,'w');
 await writer.truncate(8*1024*1024);await writer.close();
 const original=fs.open;let bytes=0,closed=false;
 fs.open=async(...args)=>{const handle=await original(...args),read=handle.read.bind(handle),close=handle.close.bind(handle);
  handle.read=async(...readArgs)=>{const result=await read(...readArgs);bytes+=result.bytesRead;return result;};
  handle.close=async()=>{await close();closed=true;};return handle;
 };t.after(()=>{fs.open=original;});
 await assert.rejects(f.lyrics(),/가사 파일이 너무 큽니다/);
 assert.ok(bytes>0&&bytes<=1024*1024+64*1024,'Rejected file must not be read in full');assert.equal(closed,true);
});
test('decoded-character limit accepts multibyte lyrics, rejects oversized LRC without TXT fallback and closes the file',async t=>{
 const f=await fixture(t),lrc=f.file.replace('.wav','.lrc'),txt=f.file.replace('.wav','.txt');
 await fs.writeFile(lrc,'한'.repeat(1024*1024));assert.equal((await f.lyrics()).line[0].value.length,1024*1024);
 await fs.writeFile(lrc,'x'.repeat(1024*1024+1));await fs.writeFile(txt,'fallback must not hide the size error');
 await assert.rejects(f.lyrics(),/가사 파일이 너무 큽니다/);
 await fs.rename(lrc,lrc+'.old');await fs.unlink(lrc+'.old');
 assert.deepEqual((await f.lyrics()).line,[{value:'fallback must not hide the size error'}]);
 await fs.unlink(txt);assert.deepEqual((await f.lyrics()).line,[]);
});
test('lyrics cannot follow a sidecar symlink outside the registered root',async t=>{
 const f=await fixture(t),outside=path.join(f.base,'outside.txt'),lrc=f.file.replace('.wav','.lrc'),txt=f.file.replace('.wav','.txt');
 await fs.writeFile(outside,'private outside text');await fs.writeFile(txt,'inside fallback');
 try{await fs.symlink(outside,lrc);}catch(error){if(['EPERM','EACCES','ENOTSUP'].includes(error.code)){t.skip('File symlink creation is unavailable');return;}throw error;}
 assert.deepEqual((await f.lyrics()).line,[{value:'inside fallback'}]);
 await fs.unlink(lrc);await fs.symlink(txt,lrc);assert.deepEqual((await f.lyrics()).line,[{value:'inside fallback'}]);
});
