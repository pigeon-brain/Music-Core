const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {LocalFiles}=require('../local-files.cjs');

test('local album pages preserve representatives, counts, filters and ordering without parsing off-page metadata',async t=>{
 const folder=await fs.mkdtemp(path.join(os.tmpdir(),'music-album-pages-'));
 const adapter=new LocalFiles(folder),item={id:'scope'};
 t.after(async()=>{adapter.close();await fs.rm(folder,{recursive:true,force:true});});
 const put=adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
 adapter.db.exec('BEGIN');
 for(let i=0;i<600;i++)for(let j=0;j<3;j++){
  const id=`song-${i}-${j}`,album=`album-${i}`,name=`앨범 ${String(599-i).padStart(3,'0')}`;
  const song={id,album:name,albumId:album,albumArtists:[{id:`artist-${i%7}`,name:['Z','Á','a','日本語','한글','ä','A'][i%7]}],title:`곡 ${j}`,year:2000+i%20,
   created:`2020-01-${String(1+i%28).padStart(2,'0')}T00:00:00.000Z`,genres:[{name:i%2?'Anime':'Rock'}],composer:['unused metadata'.repeat(600)]};
  put.run('scope',id,'unused',0,0,'seen',album,`artist-${i%7}`,song.title,JSON.stringify(song));
  adapter.indexArtists(item.id,song);
 }
 put.run('other','hidden','unused',0,0,'seen','hidden','artist','hidden',JSON.stringify({id:'hidden',album:'000',albumArtists:[{id:'hidden',name:'hidden'}]}));
 adapter.db.exec('COMMIT');
 const reference=adapter.albums(item);
 const original=JSON.parse;let parsed=0;
 JSON.parse=(...args)=>{parsed++;return original(...args);};
 try{
  const page=await adapter.request(item,'getAlbumList2',{type:'alphabeticalByName',offset:137,size:48});
  assert.equal(parsed,48);assert.equal(page.total,600);
  assert.deepEqual(page.data.albumList2.album,reference.slice(137,185));
  assert.ok(page.data.albumList2.album.every(a=>a.songCount===3));
 }finally{JSON.parse=original;}
 assert.deepEqual((await adapter.request(item,'getAlbumList2',{type:'alphabeticalByArtist',size:1000})).data.albumList2.album,[...reference].sort((a,b)=>a.artist.localeCompare(b.artist)));
 parsed=0;JSON.parse=(...args)=>{parsed++;return original(...args);};
 try{
  const byArtist=await adapter.request(item,'getAlbumList2',{type:'alphabeticalByArtist',offset:19,size:51});
  assert.equal(parsed,51);assert.deepEqual(byArtist.data.albumList2.album,[...reference].sort((a,b)=>a.artist.localeCompare(b.artist)).slice(19,70));
 }finally{JSON.parse=original;}
 const newest=await adapter.request(item,'getAlbumList2',{type:'newest',offset:27,size:31});
 assert.deepEqual(newest.data.albumList2.album,[...reference].sort((a,b)=>b.created.localeCompare(a.created)).slice(27,58));
 const genreReference=adapter.albums(item," AND EXISTS(SELECT 1 FROM json_each(json_extract(body,'$.genres')) WHERE json_extract(value,'$.name')=?)",['Anime']);
 const genre=await adapter.request(item,'getAlbumList2',{type:'byGenre',genre:'Anime',offset:37,size:11});
 assert.equal(genre.total,300);assert.deepEqual(genre.data.albumList2.album,genreReference.slice(37,48));
 const search=await adapter.request(item,'search3',{query:'앨범 1',songCount:0,albumOffset:7,albumCount:13});
 assert.equal(search.total,300);assert.deepEqual(search.data.searchResult3.album,reference.filter(a=>a.name.includes('앨범 1')).slice(7,20));
 const beyond=await adapter.request(item,'getAlbumList2',{offset:700,size:48});
 assert.equal(beyond.total,600);assert.deepEqual(beyond.data.albumList2.album,[]);
 const random=await adapter.request(item,'getAlbumList2',{type:'random',size:48});
 assert.equal(random.total,600);assert.equal(random.data.albumList2.album.length,48);
 assert.equal(new Set(random.data.albumList2.album.map(a=>a.id)).size,48);
 assert.ok(random.data.albumList2.album.every(a=>reference.some(r=>r.id===a.id)));
 const album=await adapter.request(item,'getAlbum',{id:'album-13'});
 assert.equal(album.data.album.song.length,3);
 const artistReference=adapter.db.prepare(`SELECT artist id,MIN(json_extract(body,'$.albumArtists[0].name')) name,
  NULL musicBrainzId,MIN(id) coverArt,COUNT(DISTINCT album) albumCount,COUNT(*) songCount
  FROM songs WHERE scope=? GROUP BY artist ORDER BY name,artist`).all(item.id);
 assert.deepEqual((await adapter.request(item,'getArtists')).data.artists.index[0].artist,artistReference);
 const missing=await adapter.request({id:'absent'},'getAlbumList2',{size:48});
 assert.equal(missing.total,0);assert.deepEqual(missing.data.albumList2.album,[]);
});
