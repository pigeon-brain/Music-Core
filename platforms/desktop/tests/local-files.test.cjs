const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {LocalFiles}=require('../local-files.cjs');
const {Connections}=require('../connections.cjs');
function wav(){const bytes=Buffer.alloc(16044);bytes.write('RIFF');bytes.writeUInt32LE(bytes.length-8,4);bytes.write('WAVEfmt ',8);bytes.writeUInt32LE(16,16);bytes.writeUInt16LE(1,20);bytes.writeUInt16LE(1,22);bytes.writeUInt32LE(8000,24);bytes.writeUInt32LE(16000,28);bytes.writeUInt16LE(2,32);bytes.writeUInt16LE(16,34);bytes.write('data',36);bytes.writeUInt32LE(16000,40);return bytes;}

test('metadata worker serializes requests, releases idle parser and restarts after idle',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-metadata-'));
 const {MetadataReader}=require('../metadata-reader.cjs'),reader=new MetadataReader();
 t.after(async()=>{reader.close();await fs.rm(root,{recursive:true,force:true});});
 const file=path.join(root,'test.wav');await fs.writeFile(file,wav());
 const results=await Promise.all([reader.read(file),reader.read(file),reader.read(file,true)]);
 assert.equal(results[0].format.duration,1);assert.equal(results[1].format.sampleRate,8000);assert.equal(results[2],null);
 await new Promise(r=>setTimeout(r,1200));assert.equal(reader.worker,null);
 await assert.rejects(reader.read(path.join(root,'missing.wav')));
 assert.equal((await reader.read(file)).format.duration,1);
 reader.close();await assert.rejects(reader.read(file));
});
test('local folder indexes persist, isolate scopes and never start a Core server',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-files-'));t.after(()=>fs.rm(root,{recursive:true,force:true}));
 const music=path.join(root,'music');await fs.mkdir(music);await fs.writeFile(path.join(music,'One.wav'),wav());await fs.writeFile(path.join(music,'One.lrc'),'[00:00.20]first\n[00:00.80]last');
 const connections=new Connections(root,{}),item=await connections.folder(music);connections.select(item.id);
 assert.equal(new Connections(root,{}).data.activeId,item.id);assert.equal(item.kind,'files');
 let adapter=new LocalFiles(root);await adapter.start(item);const page=await adapter.request(item,'search3',{songCount:1,query:'One'});assert.equal(page.total,1);const song=page.data.searchResult3.song[0];assert.equal(song.samplingRate,8000);assert.equal(song.duration,1);assert.equal((await adapter.request(item,'getAlbum',{id:song.albumId})).data.album.song.length,1);
 assert.equal((await adapter.request(item,'getLyricsBySongId',{id:song.id})).data.lyricsList.structuredLyrics[0].line[0].start,200);
 await assert.rejects(adapter.file({...item,id:'different-account'},song.id));await assert.rejects(adapter.file(item,'../../other'));
 adapter.close();adapter=new LocalFiles(root);assert.equal((await adapter.request(item,'getScanStatus')).data.scanStatus.count,1);
 await fs.unlink(path.join(music,'One.wav'));await adapter.start(item);assert.equal((await adapter.request(item,'getScanStatus')).data.scanStatus.count,0);adapter.close();
});

test('local disc summary batches read only selected album identities and do not read song bodies',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-disc-summary-'));
 const adapter=new LocalFiles(root);t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 const put=adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
 for(const [id,album,disc] of [['a1','a',0],['a2','a',2],['a3','a',2],['b1','b',2],['x1','x',1],['x2','x',2]]){
  const song={id,album:'Same title',albumId:album,discNumber:disc};
  put.run(album==='x'?'other':'scope',id,'unused',0,0,'seen',album,'artist',id,JSON.stringify(song));
 }
 adapter.songs=()=>{throw Error('Disc summaries must not hydrate songs');};
 const result=await adapter.request({id:'scope'},'getAlbumDiscSummaries',{ids:['a','b','x']});
 assert.deepEqual(result.data.albumDiscSummaries,{a:{disc_count:2,discs:[{number:1,label:'CD 1',count:1,cover_id:'a1'},{number:2,label:'CD 2',count:2,cover_id:'a2'}]}});
 assert.deepEqual((await adapter.request({id:'scope'},'getAlbumDiscSummaries',{ids:['b']})).data.albumDiscSummaries,{});
});
