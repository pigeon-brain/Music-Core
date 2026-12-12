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
test('rescan keeps structured Vorbis credits separate from IDs in another tag format',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-mixed-artist-tags-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const id='11111111-1111-4111-8111-111111111111';
 const text=Buffer.from('\x03MusicBrainz Artist Id\0'+id);
 const frame=Buffer.alloc(10);frame.write('TXXX');frame.writeUInt32BE(text.length,4);
 const header=Buffer.from([73,68,51,3,0,0,0,0,0,frame.length+text.length]);
 const original=taggedFlac(['TITLE=Song','ARTISTS=Vorbis artist','ALBUM=Album']);
 const mixed=Buffer.concat([header,frame,text,original]);
 const file=path.join(music,'Mixed.flac');await fs.writeFile(file,mixed);
 const adapter=new LocalFiles(root),item={id:'mixed-tags',url:music};
 t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 const tags=await adapter.metadata.read(file);
 assert.deepEqual(tags.common.musicbrainz_artistid,[id]);
 await adapter.start(item);
 const [before]=adapter.songs(item);
 assert.deepEqual(before.artists.map(artist=>[artist.name,artist.musicBrainzId]),[['Vorbis artist',undefined]]);
 assert.deepEqual(before.albumArtists,before.artists);
 const {artistReferences}=require('../artist-credits.cjs');
 const misidentified=artistReferences(tags.common,false,{structuredArtists:['Vorbis artist']});
 const old={...before,artists:misidentified,albumArtists:misidentified,artistSourceVersion:4,artistCreditsVersion:4};
 adapter.db.prepare('UPDATE songs SET body=? WHERE scope=? AND id=?').run(JSON.stringify(old),item.id,before.id);
 adapter.indexArtists(item.id,old);
 assert.equal((await adapter.request(item,'getArtistPage',{query:'Vorbis artist'})).data.artists[0].musicBrainzId,id);
 const read=adapter.metadata.read.bind(adapter.metadata);let reads=0;
 adapter.metadata.read=async(...args)=>{reads++;return read(...args);};
 await adapter.start(item);
 await adapter.start(item);
 const [after]=adapter.songs(item);
 assert.equal(reads,1);
 assert.equal(after.id,before.id);
 assert.equal(after.albumId,before.albumId);
 assert.deepEqual(after.artists,before.artists);
 const page=await adapter.request(item,'getArtistPage',{query:'Vorbis artist'});
 assert.deepEqual(page.data.artists.map(artist=>artist.id),[after.artists[0].id]);
 assert.deepEqual(await fs.readFile(file),mixed);
});
test('an existing local folder indexes file-tag contributors on rescan without changing IDs',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-local-contributors-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const file=path.join(music,'Tagged.flac'),tags=['TITLE=Song','ARTIST=Lead','ALBUM=Album'];
 await fs.writeFile(file,taggedFlac(tags));
 const adapter=new LocalFiles(root),item={id:'contributors',url:music};
 t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 await adapter.start(item);
 const [before]=adapter.songs(item);

 const composerIds=['11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'];
 const bytes=taggedFlac([...tags,'LYRICIST=Writer; Duo','REMIXER=DJ、Mix','CONDUCTOR=Writer; Duo',
  'GUEST_ARTIST=Guest & Choir','COMPOSER=Same Composer','COMPOSER=Same Composer',
  ...composerIds.map(id=>'MUSICBRAINZ_COMPOSERID='+id)]);
 await fs.writeFile(file,bytes);
 const stat=await fs.stat(file);
 const old={...before,artistSourceVersion:3,artistCreditsVersion:3};
 adapter.db.prepare('UPDATE songs SET mtime=?,size=?,body=? WHERE scope=? AND id=?')
  .run(stat.mtimeMs,stat.size,JSON.stringify(old),item.id,before.id);
 const read=adapter.metadata.read.bind(adapter.metadata);let reads=0;
 adapter.metadata.read=async(...args)=>{reads++;return read(...args);};

 await adapter.start(item);
 const song=(await adapter.request(item,'getSong',{id:before.id})).data.song;
 assert.equal(song.albumId,before.albumId);
 assert.deepEqual(song.artists,before.artists);
 assert.deepEqual(song.contributors.map(({role,artist})=>[role,artist.name]),[
  ['lyricist','Writer; Duo'],['remixer','DJ、Mix'],['conductor','Writer; Duo'],
  ['featured','Guest & Choir'],['composer','Same Composer'],['composer','Same Composer'],
 ]);
 assert.deepEqual(song.composer,['Same Composer']);
 const composers=song.contributors.filter(credit=>credit.role==='composer').map(credit=>credit.artist);
 assert.deepEqual(composers.map(artist=>artist.musicBrainzId),composerIds);
 assert.notEqual(composers[0].id,composers[1].id);
 const byComposer=await adapter.request(item,'getArtistSongs',{id:composers[1].id,role:'composer'});
 assert.deepEqual(byComposer.data.songs.map(value=>value.id),[before.id]);
 const byGuest=await adapter.request(item,'getArtistSongs',{id:song.contributors[3].artist.id,role:'featured'});
 assert.deepEqual(byGuest.data.songs.map(value=>value.id),[before.id]);
 const writer=song.contributors[0].artist;
 assert.equal(song.contributors[2].artist.id,writer.id);
 const search=(await adapter.request(item,'search3',{query:'Writer',songCount:0,albumCount:0})).data.searchResult3.artist;
 assert.deepEqual(search.map(a=>[a.id,a.songCount]),[[writer.id,1]]);
 const detail=(await adapter.request(item,'getArtist',{id:writer.id})).data.artist;
 assert.deepEqual(detail.song.map(s=>s.id),[before.id]);
 assert.deepEqual(detail.album.map(a=>a.id),[before.albumId]);
 await assert.rejects(adapter.request({id:'another-folder'},'getArtist',{id:writer.id}));
 assert.deepEqual(await fs.readFile(file),bytes);
 await adapter.start(item);
 assert.equal(reads,1);

 await fs.writeFile(file,taggedFlac(tags));
 await adapter.start(item);
 await assert.rejects(adapter.request(item,'getArtist',{id:writer.id}));
});
test('local artist roles scope song and album pages by identity before pagination',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-artist-role-pages-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const fixtures=[
  ['A.flac',['TITLE=Ａ 100%','ARTIST=Soloist','ALBUM=First','LYRICIST=Writer','CONDUCTOR=Writer']],
  ['B.flac',['TITLE=Beta','ARTIST=Soloist','ALBUM=Second','LYRICIST=Writer']],
  ['C.flac',['TITLE=Gamma','ARTIST=Writer','ALBUM=Third']],
  ['D.flac',['TITLE=Delta','ARTIST=Writer','ALBUM=Fourth','MUSICBRAINZ_ARTISTID=11111111-1111-4111-8111-111111111111']],
 ];
 for(const [name,tags] of fixtures)await fs.writeFile(path.join(music,name),taggedFlac(tags));
 const adapter=new LocalFiles(root),item={id:'artist-roles',url:music};
 t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 await adapter.start(item);
 const catalog=(await adapter.request(item,'getArtists')).data.artists.index[0].artist;
 const writers=catalog.filter(artist=>artist.name==='Writer');
 assert.equal(writers.length,2);
 for(const offset of [0,1,2]){
  const page=await adapter.request(item,'getArtistPage',{query:'Ｗｒｉｔｅｒ',offset,count:1});
  assert.equal(page.total,2);
  assert.deepEqual(page.data.artists,writers.slice(offset,offset+1).map(artist=>({...artist,homonym:true})));
 }
 const single=await adapter.request(item,'getArtistPage',{query:'soloist',count:1});
 assert.equal(single.total,1);
 assert.equal(single.data.artists[0].homonym,undefined);
 const foreignPage=await adapter.request({id:'other-folder'},'getArtistPage',{query:'writer',count:1});
 assert.deepEqual(foreignPage,{data:{artists:[]},total:0});
 const {id}=writers.find(artist=>!artist.musicBrainzId);
 const detail=(await adapter.request(item,'getArtist',{id,includeSongs:false})).data.artist;
 assert.deepEqual(detail.roles,{album:1,conductor:1,lyricist:2,primary:1});
 assert.equal(detail.songCount,3);
 assert.equal(detail.song,undefined);
 const selected=(await adapter.request(item,'getArtist',{id,role:'conductor',includeSongs:false})).data.artist;
 assert.deepEqual(selected.album.map(album=>album.name),['First']);
 assert.deepEqual(selected.roles,detail.roles);

 const lyrics=await adapter.request(item,'getArtistSongs',{id,role:'lyricist',offset:1,count:1,sort:'album',descending:true});
 assert.equal(lyrics.total,2);
 assert.deepEqual(lyrics.data.songs.map(song=>song.title),['Ａ 100%']);
 const searched=await adapter.request(item,'getArtistSongs',{id,role:'lyricist',query:'a 100%'});
 assert.equal(searched.total,1);
 assert.deepEqual(searched.data.songs.map(song=>song.title),['Ａ 100%']);
 const unrelated=await adapter.request(item,'getArtistSongs',{id,role:'conductor',query:'Beta'});
 assert.deepEqual(unrelated,{data:{songs:[]},total:0});
 const foreign=await adapter.request({id:'other-folder'},'getArtistSongs',{id,role:'lyricist'});
 assert.deepEqual(foreign,{data:{songs:[]},total:0});
 await assert.rejects(adapter.request(item,'getArtistSongs',{id,role:'unsupported'}),/역할/);
});
test('older local indexes pick up R128 comments without changing track or album identity',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-r128-refresh-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const file=path.join(music,'Tagged.flac'),bytes=taggedFlac([
  'TITLE=Tagged song','R128_TRACK_GAIN=-2816','R128_ALBUM_GAIN=-2048','R128_ALBUM_GAIN=-2048'
 ]);
 await fs.writeFile(file,bytes);
 const adapter=new LocalFiles(root),item={id:'r128',url:music};
 t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 await adapter.start(item);
 const [first]=adapter.songs(item);
 assert.equal(first.r128TrackGain,-2816);
 assert.equal(first.r128AlbumGain,undefined);
 const old={...first,playbackTagVersion:1};
 delete old.r128TrackGain;
 adapter.db.prepare('UPDATE songs SET body=? WHERE scope=? AND id=?').run(JSON.stringify(old),item.id,first.id);
 await adapter.start(item);
 const [restored]=adapter.songs(item);
 assert.equal(restored.id,first.id);
 assert.equal(restored.albumId,first.albumId);
 assert.equal(restored.r128TrackGain,-2816);
 assert.equal(restored.r128AlbumGain,undefined);
 assert.deepEqual(await fs.readFile(file),bytes);
});
test('version-one local indexes refresh feature credits and preserve distinct same-name IDs from FLAC',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-v1-artist-refresh-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const mbids=['11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222'];
 const fixtures=[
  {name:'Homonyms.flac',artist:'Same name',tags:['ARTIST=Same name','ARTISTS=Same name','ARTISTS=Same name','ALBUMARTIST=Same name','ALBUMARTISTS=Same name','ALBUMARTISTS=Same name',
   ...mbids.flatMap(id=>['MUSICBRAINZ_ARTISTID='+id,'MUSICBRAINZ_ALBUMARTISTID='+id])]},
  {name:'Compact.flac',artist:'Lead feat.Guest',tags:['ARTIST=Lead feat.Guest','ALBUMARTIST=Lead ft.Guest']},
 ];
 const adapter=new LocalFiles(root);t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 const item={id:'existing',url:music};
 for(const fixture of fixtures){
  fixture.bytes=taggedFlac(['TITLE='+fixture.name,'ALBUM=Old album',...fixture.tags]);
  fixture.file=path.join(music,fixture.name);await fs.writeFile(fixture.file,fixture.bytes);
  const stat=await fs.stat(fixture.file);
  fixture.id=require('node:crypto').createHash('sha256').update(fixture.name).digest('hex');
  const credit={id:'old-'+fixture.id,name:fixture.artist};
  const song={id:fixture.id,albumId:'existing-album',title:fixture.name,album:'Old album',artist:fixture.artist,
   artists:[credit],albumArtists:[credit],artistCreditsVersion:1,artistSourceVersion:1,playbackTagVersion:1};
  adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)').run(item.id,fixture.id,fixture.file,stat.mtimeMs,stat.size,'old',
   song.albumId,credit.id,fixture.name.toLowerCase(),JSON.stringify(song));
  adapter.indexArtists(item.id,song);
 }
 const unresolved=async()=>JSON.parse((await adapter.request(item,'getScanStatus')).data.scanStatus.revision).unresolvedArtistTags;
 assert.equal(await unresolved(),2);
 const get=async fixture=>(await adapter.request(item,'getSong',{id:fixture.id})).data.song;
 assert.equal((await get(fixtures[0])).artists.length,1);
 const read=adapter.metadata.read.bind(adapter.metadata);let reads=0,failCompact=true;
 adapter.metadata.read=async file=>{
  reads++;
  if(failCompact&&path.basename(file)===fixtures[1].name)throw Error('temporary metadata read failure');
  return read(file);
 };
 await adapter.start(item);
 assert.equal(await unresolved(),1);
 assert.deepEqual((await get(fixtures[1])).artists.map(a=>a.name),['Lead feat.Guest']);
 const homonyms=await get(fixtures[0]);
 assert.deepEqual(homonyms.artists.map(a=>a.musicBrainzId),mbids);
 assert.deepEqual(homonyms.albumArtists.map(a=>a.musicBrainzId),mbids);
 assert.notEqual(homonyms.artists[0].id,homonyms.artists[1].id);

 failCompact=false;await adapter.start(item);
 assert.equal(await unresolved(),0);
 assert.deepEqual((await get(fixtures[1])).artists.map(a=>a.name),['Lead','Guest']);
 assert.deepEqual((await get(fixtures[1])).albumArtists.map(a=>a.name),['Lead','Guest']);
 const catalog=(await adapter.request(item,'getArtists')).data.artists.index[0].artist;
 assert.deepEqual(catalog.filter(a=>a.name==='Same name').map(a=>a.musicBrainzId).sort(),mbids);
 for(const fixture of fixtures){
  const song=await get(fixture);
  assert.equal(song.id,fixture.id);assert.equal(song.albumId,'existing-album');
  assert.deepEqual(await fs.readFile(fixture.file),fixture.bytes);
 }
 await adapter.start(item);assert.equal(reads,3);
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
