const fs=require('node:fs/promises'),path=require('node:path'),crypto=require('node:crypto');
const {DatabaseSync}=require('node:sqlite');
const {pathToFileURL}=require('node:url');
const {MetadataReader}=require('./metadata-reader.cjs');
const {readBoundedFileText,TEXT_LIMIT}=require('./bounded-file-text.cjs');
const {artistReferences,normalizeSong}=require('./artist-credits.cjs');
const audio=/\.(mp3|flac|m4a|mp4|ogg|opus|wav|aiff?|ape|wv|dsf|dff|wma)$/i;
const hash=value=>crypto.createHash('sha256').update(value).digest('hex');
/** Local file adapter. SQLite stores the catalog; audio is streamed by Electron,
 * and music-metadata reads tags without keeping embedded pictures in the index.
 * This adapter starts no HTTP server or Python process. */
class LocalFiles {
 constructor(directory){
  this.db=new DatabaseSync(path.join(directory,'player-files.sqlite'));
  this.db.exec('PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS songs(scope TEXT,id TEXT,path TEXT,mtime REAL,size INTEGER,seen TEXT,album TEXT,artist TEXT,title TEXT,body TEXT,PRIMARY KEY(scope,id)); CREATE INDEX IF NOT EXISTS by_title ON songs(scope,title,id); CREATE INDEX IF NOT EXISTS by_album ON songs(scope,album); CREATE INDEX IF NOT EXISTS by_artist ON songs(scope,artist);');
  this.scans=new Map();this.errors=new Map();
  this.db.exec('CREATE INDEX IF NOT EXISTS by_path ON songs(scope,path)');
  this.db.exec('CREATE TABLE IF NOT EXISTS song_artists(scope TEXT NOT NULL,song TEXT NOT NULL,artist TEXT NOT NULL,role TEXT NOT NULL,name TEXT NOT NULL,mbid TEXT,PRIMARY KEY(scope,song,artist,role)); CREATE INDEX IF NOT EXISTS by_artist_credit ON song_artists(scope,artist,song);');
  this.artistPut=this.db.prepare('INSERT OR REPLACE INTO song_artists VALUES(?,?,?,?,?,?)');
  this.artistDelete=this.db.prepare('DELETE FROM song_artists WHERE scope=? AND song=?');
  if(this.db.prepare('PRAGMA user_version').get().user_version<1){
   // Upgrade saved JSON and relationships, preserving song/album/file identities.
   // No source files or audio tags are read during this one-time migration.
   this.db.exec('BEGIN IMMEDIATE');try{
    const update=this.db.prepare('UPDATE songs SET body=? WHERE scope=? AND id=?');
    for(const row of this.db.prepare('SELECT scope,id,body FROM songs').iterate()){const song=normalizeSong(JSON.parse(row.body));update.run(JSON.stringify(song),row.scope,row.id);this.indexArtists(row.scope,song);}
    this.db.exec('PRAGMA user_version=1; COMMIT');
   }catch(error){this.db.exec('ROLLBACK');throw error;}
  }
  this.metadata=new MetadataReader();
 }
 indexArtists(scope,song){this.artistDelete.run(scope,song.id);for(const [role,values]of [['track',song.artists],['album',song.albumArtists]])for(const artist of values||[])this.artistPut.run(scope,song.id,artist.id,role,artist.name,artist.musicBrainzId||artist.musicbrainzId||null);}
 async root(item){const root=await fs.realpath(item.url);if(!(await fs.stat(root)).isDirectory())throw Error('음악 폴더를 찾을 수 없습니다.');return root;}
 async file(item,id){
  const row=this.db.prepare('SELECT path FROM songs WHERE scope=? AND id=?').get(item.id,String(id));if(!row)throw Error('곡을 찾을 수 없습니다.');
  const root=await this.root(item),file=await fs.realpath(row.path),relative=path.relative(root,file);
  if(relative==='..'||relative.startsWith('..'+path.sep)||path.isAbsolute(relative))throw Error('등록된 음악 폴더 밖의 파일입니다.');return file;
 }
 start(item){if(!this.scans.has(item.id)){const work=this.scan(item).catch(e=>{this.errors.set(item.id,e.message);}).finally(()=>this.scans.delete(item.id));this.scans.set(item.id,work);}return this.scans.get(item.id);}
 async scan(item){
  const root=await this.root(item),seen=crypto.randomUUID();this.errors.delete(item.id);
  const old=this.db.prepare(`SELECT mtime,size,album,json_extract(body,'$.artistSourceVersion') artistSourceVersion,
   json_extract(body,'$.playbackTagVersion') playbackTagVersion FROM songs WHERE scope=? AND id=?`);
  const mark=this.db.prepare('UPDATE songs SET seen=? WHERE scope=? AND id=?');
  const put=this.db.prepare('INSERT OR REPLACE INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
  const visit=async folder=>{const entries=await fs.opendir(folder);for await(const entry of entries){
   const file=path.join(folder,entry.name);if(entry.isSymbolicLink())continue;
   if(entry.isDirectory()){await visit(file);continue;}if(!entry.isFile()||!audio.test(entry.name))continue;
   const stat=await fs.stat(file),id=hash(path.relative(root,file)),saved=old.get(item.id,id);
   if(saved&&saved.mtime===stat.mtimeMs&&saved.size===stat.size&&saved.artistSourceVersion===1&&saved.playbackTagVersion===1){mark.run(seen,item.id,id);continue;}
   try{
    const {common:c,format:f,artistTagSource}=await this.metadata.read(file);
    const album=c.album||path.basename(folder),artist=c.albumartist||artistTagSource?.structuredAlbumArtists?.join('、')||c.artist||'알 수 없는 아티스트',artistId=hash(artist);
    const albumId=saved&&saved.mtime===stat.mtimeMs&&saved.size===stat.size?saved.album:hash(JSON.stringify([path.relative(root,folder),album,artist]));
    const artists=artistReferences(c,false,artistTagSource),albumArtists=artistReferences(c,true,artistTagSource);
    const song={id,title:c.title||path.basename(file,path.extname(file)),album,albumId,artist:c.artist||c.artists?.join(', ')||artist,artistId:artists[0].id,
     artists,albumArtists,artistTagSource,artistCreditsVersion:1,artistSourceVersion:1,playbackTagVersion:1,
     duration:f.duration||0,year:c.year,track:c.track.no,discNumber:c.disk.no,suffix:path.extname(file).slice(1),bitRate:f.bitrate?Math.round(f.bitrate/1000):0,
     samplingRate:f.sampleRate,bitDepth:f.bitsPerSample,genre:c.genre?.join(', '),genres:c.genre?.map(name=>({name})),composer:c.composer,coverArt:id,path:file,created:stat.birthtime.toISOString(),
     replayGain:{trackGain:c.replaygain_track_gain?.dB,albumGain:c.replaygain_album_gain?.dB,trackPeak:c.replaygain_track_peak?.ratio,albumPeak:c.replaygain_album_peak?.ratio}};
    this.db.exec('BEGIN');try{put.run(item.id,id,file,stat.mtimeMs,stat.size,seen,albumId,artistId,song.title.toLocaleLowerCase(),JSON.stringify(song));this.indexArtists(item.id,song);this.db.exec('COMMIT');}catch(error){this.db.exec('ROLLBACK');throw error;}
   }catch{this.errors.set(item.id,'일부 파일의 태그를 읽지 못했습니다. 원본 파일은 변경하지 않습니다.');mark.run(seen,item.id,id);}
  }};
  await visit(root);
  // Interrupted/unavailable scans never discard the previous index.
  this.db.prepare('DELETE FROM songs WHERE scope=? AND seen<>?').run(item.id,seen);
  this.db.prepare('DELETE FROM song_artists WHERE scope=? AND NOT EXISTS (SELECT 1 FROM songs WHERE songs.scope=song_artists.scope AND songs.id=song_artists.song)').run(item.id);
 }
 songs(item,where='',args=[],offset=0,limit=500){return this.db.prepare('SELECT body FROM songs WHERE scope=? '+where+' ORDER BY title,id LIMIT ? OFFSET ?').all(item.id,...args,limit,offset).map(r=>JSON.parse(r.body));}
 albums(item,where='',args=[],page){
  // Keep the same representative and album identity. Page inside SQLite before
  // transferring full metadata strings and parsing them into JavaScript.
  const grouped='SELECT album,MIN(body) body,COUNT(*) count FROM songs WHERE scope=? '+where+' GROUP BY album';
  const order=page?.type==='random'?'random()':page?.type==='newest'?"json_extract(body,'$.created') DESC,json_extract(body,'$.album')":"json_extract(body,'$.album')";
  const rows=this.db.prepare('SELECT * FROM ('+grouped+') ORDER BY '+order+(page?' LIMIT ? OFFSET ?':'')).all(item.id,...args,...(page?[page.limit,page.offset]:[]));
  return rows.map(r=>{const s=JSON.parse(r.body);return {id:r.album,name:s.album,artist:s.albumArtists[0].name,artistId:s.albumArtists[0].id,artists:s.albumArtists,coverArt:s.id,songCount:r.count,year:s.year,created:s.created};});
 }
 albumCount(item,where='',args=[]){return this.db.prepare('SELECT COUNT(DISTINCT album) count FROM songs WHERE scope=? '+where).get(item.id,...args).count;}
 albumArtistPage(item,offset,limit){
  // SQLite's default collation does not implement localeCompare. Sort only
  // identity/name scalars in JS, then hydrate metadata for the selected page.
  const rows=this.db.prepare("SELECT album,json_extract(body,'$.albumArtists[0].name') artist FROM (SELECT album,MIN(body) body FROM songs WHERE scope=? GROUP BY album) ORDER BY json_extract(body,'$.album')").all(item.id);
  const ids=rows.sort((a,b)=>a.artist.localeCompare(b.artist)).slice(offset,offset+limit).map(r=>r.album);
  if(!ids.length)return [];
  const albums=new Map();
  for(let start=0;start<ids.length;start+=500){
   const batch=ids.slice(start,start+500);
   for(const album of this.albums(item,' AND album IN ('+batch.map(()=>'?').join(',')+')',batch))albums.set(album.id,album);
  }
  return ids.map(id=>albums.get(id));
 }
 discSummaries(item,ids){
  if(!Array.isArray(ids)||ids.length>500)throw Error('앨범 요약은 한 번에 최대 500개까지 지원합니다.');
  if(!ids.length)return {};
  const disc="CASE WHEN CAST(json_extract(body,'$.discNumber') AS INTEGER)>0 THEN CAST(json_extract(body,'$.discNumber') AS INTEGER) ELSE 1 END";
  // IDs are existing album identities, never names. Only scalar JSON fields
  // for this page enter JS, without reading individual song bodies or tags.
  const rows=this.db.prepare(`SELECT album,${disc} disc,COUNT(*) count,MIN(id) cover FROM songs WHERE scope=? AND album IN (${ids.map(()=>'?').join(',')}) GROUP BY album,${disc} ORDER BY album,disc`).all(item.id,...ids.map(String));
  const groups={};for(const r of rows)(groups[r.album]??=[]).push({number:r.disc,label:`CD ${r.disc}`,count:r.count,cover_id:r.cover});
  return Object.fromEntries(Object.entries(groups).filter(([,discs])=>discs.length>1).map(([id,discs])=>[id,{disc_count:discs.length,discs}]));
 }
 async request(item,endpoint,p={}){
  if(endpoint==='startScan'){this.start(item);return {data:{scanStatus:{scanning:true}},total:null};}
  if(endpoint==='ping')return {data:{},total:null};
  const count=this.db.prepare('SELECT COUNT(*) count FROM songs WHERE scope=?').get(item.id).count;
  if(!count&&this.scans.has(item.id))await this.scans.get(item.id);
  let data={},total=null;
  const n=(key,fallback)=>Math.max(0,Math.min(1000000,Number(p[key])||fallback));
  if(endpoint==='getScanStatus'){const s=this.db.prepare("SELECT COUNT(*) count,SUM(mtime) modified,SUM(size) bytes,SUM(CASE WHEN json_extract(body,'$.artistSourceVersion')=1 THEN 0 ELSE 1 END) unresolvedArtistTags FROM songs WHERE scope=?").get(item.id);data={scanStatus:{count:s.count,revision:JSON.stringify({...s,artistCreditsVersion:1}),scanning:this.scans.has(item.id),error:this.errors.get(item.id)||null}};}
  else if(endpoint==='getMusicFolders')data={musicFolders:{musicFolder:[{id:item.id,name:item.name||path.basename(item.url)}]}};
  else if(endpoint==='getFolderPage')data={folderPage:await require('./local-folders.cjs').folderPage(this,item,p)};
  else if(endpoint==='getAlbumDiscSummaries')data={albumDiscSummaries:this.discSummaries(item,p.ids)};
  else if(endpoint==='search3'){
   const query=String(p.query||'').toLocaleLowerCase(),where=query?' AND (title LIKE ? ESCAPE \'\\\' OR lower(json_extract(body,\'$.album\')) LIKE ? ESCAPE \'\\\' OR lower(json_extract(body,\'$.artist\')) LIKE ? ESCAPE \'\\\')':'',term='%'+query.replace(/[\\%_]/g,'\\$&')+'%',args=query?[term,term,term]:[];
   total=this.db.prepare('SELECT COUNT(*) count FROM songs WHERE scope=? '+where).get(item.id,...args).count;
   const artists=p.artistCount===0?[]:this.db.prepare('SELECT a.artist id,MIN(a.name) name,MIN(a.mbid) musicBrainzId,MIN(s.id) coverArt,COUNT(DISTINCT s.album) albumCount,COUNT(DISTINCT s.id) songCount FROM song_artists a JOIN songs s ON s.scope=a.scope AND s.id=a.song WHERE a.scope=? '+(query?"AND lower(a.name) LIKE ? ESCAPE '\\' ":'')+'GROUP BY a.artist ORDER BY MIN(a.name),a.artist LIMIT ? OFFSET ?').all(item.id,...(query?[term]:[]),Math.min(n('artistCount',20),500),n('artistOffset',0));
   data={searchResult3:{song:p.songCount===0?[]:this.songs(item,where,args,n('songOffset',0),Math.min(n('songCount',100),500)),album:p.albumCount===0?[]:this.albums(item,where,args,{offset:n('albumOffset',0),limit:n('albumCount',20)}),artist:artists}};
  }else if(endpoint==='getSong'){const song=this.songs(item,' AND id=?',[String(p.id)],0,1)[0];if(!song)throw Error('곡을 찾을 수 없습니다.');data={song};}
  else if(endpoint==='getAlbum'){const album=this.albums(item,' AND album=?',[String(p.id)])[0];if(!album)throw Error('앨범을 찾을 수 없습니다.');data={album:{...album,song:this.songs(item,' AND album=?',[String(p.id)],0,5000)}};}
  else if(endpoint==='getAlbumList2'){
   const offset=n('offset',0),limit=n('size',48),where=p.type==='byGenre'?" AND EXISTS(SELECT 1 FROM json_each(json_extract(body,'$.genres')) WHERE json_extract(value,'$.name')=?)":'',args=p.type==='byGenre'?[String(p.genre)]:[];
   total=this.albumCount(item,where,args);
   const albums=p.type==='alphabeticalByArtist'?this.albumArtistPage(item,offset,limit):this.albums(item,where,args,{offset,limit,type:p.type});
   data={albumList2:{album:albums}};
  }
  else if(endpoint==='getArtists'){
   const artists=this.db.prepare('SELECT a.artist id,MIN(a.name) name,MIN(a.mbid) musicBrainzId,MIN(s.id) coverArt,COUNT(DISTINCT s.album) albumCount,COUNT(DISTINCT s.id) songCount FROM song_artists a JOIN songs s ON s.scope=a.scope AND s.id=a.song WHERE a.scope=? GROUP BY a.artist ORDER BY MIN(a.name),a.artist').all(item.id);
   data={artists:{index:[{name:'',artist:artists}]}};
  }
  else if(['getArtist','getArtistInfo2','getArtistInfo'].includes(endpoint)){
   const artist=this.db.prepare('SELECT artist id,MIN(name) name,MIN(mbid) musicBrainzId FROM song_artists WHERE scope=? AND artist=? GROUP BY artist').get(item.id,String(p.id));if(!artist)throw Error('아티스트를 찾을 수 없습니다.');
   const where=' AND EXISTS(SELECT 1 FROM song_artists a WHERE a.scope=songs.scope AND a.song=songs.id AND a.artist=?)',args=[artist.id];
   const albumCount=this.albumCount(item,where,args),songCount=this.db.prepare('SELECT COUNT(*) count FROM songs WHERE scope=? '+where).get(item.id,...args).count;
   if(endpoint==='getArtist')data={artist:{...artist,albumCount,songCount,album:this.albums(item,where,args),song:this.songs(item,where,args,n('offset',0),Math.min(n('count',500),5000))}};
   else {const info={id:artist.id,name:artist.name,albumCount,songCount,...(artist.musicBrainzId?{musicBrainzId:artist.musicBrainzId,musicBrainzUrl:'https://musicbrainz.org/artist/'+artist.musicBrainzId}:{}),source:'file-tags',similarArtist:[]};data=endpoint==='getArtistInfo2'?{artistInfo2:info}:{artistInfo:info};}
  }
  else if(endpoint==='getGenres')data={genres:{genre:this.db.prepare("SELECT DISTINCT json_extract(value,'$.name') value FROM songs,json_each(json_extract(body,'$.genres')) WHERE scope=?").all(item.id)}};
  else if(endpoint==='getPlaylists')data={playlists:{playlist:[]}};
  else if(['star','unstar','setRating','scrobble'].includes(endpoint)){} // Common PlayerStore owns these, never rewrites audio tags.
  else if(endpoint==='getLyricsBySongId'){
   const file=await this.file(item,p.id),root=await this.root(item);let text='';
   for(const extension of ['.lrc','.txt']){
    try{text=await readBoundedFileText(file.replace(/\.[^.]+$/,extension),root,1024*1024);break;}
    catch(error){if(error.code===TEXT_LIMIT)throw error;}
   }
   const line=text.split(/\r?\n/).flatMap(value=>{const matches=[...value.matchAll(/\[(\d+):(\d+(?:\.\d+)?)\]/g)];return matches.length?matches.map(m=>({start:(Number(m[1])*60+Number(m[2]))*1000,value:value.replace(/\[[^\]]+\]/g,'').trim()})):[{value}];});
   data={lyricsList:{structuredLyrics:[{synced:line.some(l=>l.start!==undefined),line:line.filter(l=>l.value).sort((a,b)=>(a.start||0)-(b.start||0))}]}};
  }else throw Error('로컬 파일 공급자가 지원하지 않는 요청입니다.');
  return {data,total};
 }
 async artwork(item,id,original=false){
  const file=await this.file(item,id),folder=path.dirname(file);
  for(const name of ['cover.jpg','folder.jpg','cover.png','folder.png']){const cover=path.join(folder,name);try{const resolved=await fs.realpath(cover);if(path.dirname(resolved)!==folder)continue;return {url:pathToFileURL(resolved).href};}catch{}}
  return this.metadata.read(file,original?'original':true);
 }
 close(){this.metadata.close();this.db.close();}
}
module.exports={LocalFiles};
