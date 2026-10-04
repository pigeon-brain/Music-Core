const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {LocalFiles}=require('../local-files.cjs');
const {Connections}=require('../connections.cjs');
function wav(){const bytes=Buffer.alloc(16044);bytes.write('RIFF');bytes.writeUInt32LE(bytes.length-8,4);bytes.write('WAVEfmt ',8);bytes.writeUInt32LE(16,16);bytes.writeUInt16LE(1,20);bytes.writeUInt16LE(1,22);bytes.writeUInt32LE(8000,24);bytes.writeUInt32LE(16000,28);bytes.writeUInt16LE(2,32);bytes.writeUInt16LE(16,34);bytes.write('data',36);bytes.writeUInt32LE(16000,40);return bytes;}
function taggedFlac(tags){const size=value=>{const bytes=Buffer.alloc(4);bytes.writeUInt32LE(value);return bytes;};const vendor=Buffer.from('fixture'),comments=Buffer.concat([size(vendor.length),vendor,size(tags.length),...tags.flatMap(tag=>{const bytes=Buffer.from(tag);return [size(bytes.length),bytes];})]),stream=Buffer.alloc(34),header=Buffer.alloc(4);stream.writeUInt16BE(4096,0);stream.writeUInt16BE(4096,2);stream.writeBigUInt64BE((8000n<<44n)|(15n<<36n)|8000n,10);header[0]=0x84;header.writeUIntBE(comments.length,1,3);return Buffer.concat([Buffer.from('fLaC'),Buffer.from([0,0,0,34]),stream,header,comments]);}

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
test('individual CV artists index both track and album credits, expose actual tag identity and isolate libraries',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-file-artists-')),music=path.join(root,'music');await fs.mkdir(music);for(const name of ['duet.wav','guest.wav','band.wav'])await fs.writeFile(path.join(music,name),wav());
 const adapter=new LocalFiles(root);t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 const mbidA='11111111-1111-4111-8111-111111111111',mbidB='22222222-2222-4222-8222-222222222222',credit='名前(CV.foo)、別名（CV.bar）';let reads=0;
 adapter.metadata.read=async(file)=>{reads++;const name=path.basename(file),duet=name==='duet.wav',band=name==='band.wav';return {common:{title:name,album:band?'Bands':'Character songs',artist:duet?credit:band?'AC/DC':'Guest',artists:[duet?credit:band?'AC/DC':'Guest'],albumartist:band?'AC/DC':credit,musicbrainz_artistid:duet?[mbidA,mbidB]:undefined,musicbrainz_albumartistid:band?undefined:[mbidA,mbidB],track:{no:1},disk:{no:1}},format:{duration:1,sampleRate:8000}};};
 const item={id:'library-A',url:music};await adapter.start(item);const catalog=(await adapter.request(item,'getArtists')).data.artists.index[0].artist;assert.deepEqual(new Set(catalog.map(r=>r.name)),new Set(['名前(CV.foo)','別名（CV.bar）','Guest','AC/DC']));
 for(const name of ['名前(CV.foo)','別名（CV.bar）']){const artist=catalog.find(r=>r.name===name),detail=(await adapter.request(item,'getArtist',{id:artist.id})).data.artist;assert.equal(detail.album.length,1);assert.equal(detail.song.length,2);assert.equal(detail.songCount,2);assert.equal(detail.albumCount,1);const info=(await adapter.request(item,'getArtistInfo2',{id:artist.id})).data.artistInfo2;assert.equal(info.name,name);assert.ok(info.musicBrainzId===mbidA||info.musicBrainzId===mbidB);assert.equal(info.musicBrainzUrl,'https://musicbrainz.org/artist/'+info.musicBrainzId);assert.equal(info.source,'file-tags');assert.equal(info.biography,undefined);}
 const guest=catalog.find(r=>r.name==='Guest');assert.equal((await adapter.request(item,'getArtist',{id:guest.id})).data.artist.album.length,1);
 const results=(await adapter.request(item,'search3',{query:'別名',songCount:0,albumCount:0,artistCount:10})).data.searchResult3.artist;assert.equal(results.length,1);assert.equal(results[0].name,'別名（CV.bar）');
 assert.deepEqual((await adapter.request({id:'library-B'},'getArtists')).data.artists.index[0].artist,[]);await assert.rejects(adapter.request({id:'library-B'},'getArtist',{id:guest.id}));
 await adapter.start(item);assert.equal(reads,3);await fs.unlink(path.join(music,'guest.wav'));await adapter.start(item);assert.ok(!(await adapter.request(item,'getArtists')).data.artists.index[0].artist.some(r=>r.name==='Guest'));
});
test('actual Vorbis ARTISTS and custom ALBUMARTISTS cross the metadata worker intact and never change source bytes',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-explicit-artists-')),music=path.join(root,'music');await fs.mkdir(music);const file=path.join(music,'Tagged.flac'),mbidA='11111111-1111-4111-8111-111111111111',mbidB='22222222-2222-4222-8222-222222222222';
 const bytes=taggedFlac(['TITLE=Tagged song','ARTIST=Joined credit','ARTISTS=Earth, Wind & Fire','ARTISTS=AC/DC','ALBUM=Tagged album','ALBUMARTIST=Combined album credit','ALBUMARTISTS=Album; Name','ALBUMARTISTS=Album & Other','MUSICBRAINZ_ARTISTID='+mbidA,'MUSICBRAINZ_ARTISTID='+mbidB,'MUSICBRAINZ_ALBUMARTISTID='+mbidA,'MUSICBRAINZ_ALBUMARTISTID='+mbidB]);await fs.writeFile(file,bytes);
 const adapter=new LocalFiles(root);t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});const item={id:'structured',url:music};await adapter.start(item);const song=(await adapter.request(item,'search3',{songCount:1})).data.searchResult3.song[0];assert.deepEqual(song.artists.map(r=>r.name),['Earth, Wind & Fire','AC/DC']);assert.deepEqual(song.albumArtists.map(r=>r.name),['Album; Name','Album & Other']);assert.deepEqual(song.albumArtists.map(r=>r.musicBrainzId),[mbidA,mbidB]);assert.equal(song.artistTagSource.artistsExplicit,true);assert.equal(song.artistTagSource.albumArtistsExplicit,true);assert.deepEqual(await fs.readFile(file),bytes);
});
test('saved legacy index migrates artist relationships without opening files and refreshes missing tag identity once',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-legacy-artists-')),music=path.join(root,'music');await fs.mkdir(music);const file=path.join(music,'Song.wav');await fs.writeFile(file,wav());const stat=await fs.stat(file),id=require('node:crypto').createHash('sha256').update('Song.wav').digest('hex'),credit='名前(CV.foo)、別名(CV.bar)';
 let adapter=new LocalFiles(root);adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)').run('legacy',id,file,stat.mtimeMs,stat.size,'old','existing-album','combined-artist','song',JSON.stringify({id,albumId:'existing-album',title:'Song',album:'Old Album',artist:credit,artists:[{id:'combined-artist',name:credit}],albumArtists:[{id:'combined-artist',name:credit}]}));adapter.db.exec('PRAGMA user_version=0');adapter.close();
 adapter=new LocalFiles(root);t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});assert.equal(adapter.metadata.worker,null);const item={id:'legacy',url:music},catalog=(await adapter.request(item,'getArtists')).data.artists.index[0].artist;assert.equal(catalog.length,2);assert.equal((await adapter.request(item,'getSong',{id})).data.song.albumId,'existing-album');for(const artist of catalog)assert.equal((await adapter.request(item,'getArtist',{id:artist.id})).data.artist.album[0].id,'existing-album');
 let reads=0;adapter.metadata.read=async()=>{reads++;return {common:{title:'Song',artist:credit,albumartist:credit,album:'Old Album',track:{no:1},disk:{no:1}},format:{duration:1}};};const before=(await adapter.request(item,'getScanStatus')).data.scanStatus.revision;await adapter.start(item);assert.equal(reads,1);assert.equal((await adapter.request(item,'getSong',{id})).data.song.albumId,'existing-album');assert.notEqual((await adapter.request(item,'getScanStatus')).data.scanStatus.revision,before);await adapter.start(item);assert.equal(reads,1);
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
