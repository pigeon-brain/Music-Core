import test, {after} from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile,writeFile,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
import ts from 'typescript';

const directory=await mkdtemp(join(tmpdir(),'music-core-source-protocol-'));
for(const name of ['sourceProtocol','sourceProtocolServers','sourceProtocolFiles']){
  const input=await readFile(new URL(`../src/api/${name}.ts`,import.meta.url),'utf8');
  const {outputText}=ts.transpileModule(input,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}});
  await writeFile(join(directory,name+'.mjs'),outputText.replace(/from '(\.\/sourceProtocol[^']*)'/g,"from '$1.mjs'"));
}
after(()=>rm(directory,{recursive:true,force:true}));
const {createSourceRequest,sourceMediaDescriptor}=await import(pathToFileURL(join(directory,'sourceProtocol.mjs')).href);
const {parseDav}=await import(pathToFileURL(join(directory,'sourceProtocolFiles.mjs')).href);
const songParams={query:'',songCount:2,songOffset:0,albumCount:0,artistCount:0};

test('Jellyfin and Emby normalize native metadata, page and auth-free media descriptors',async()=>{
  for(const kind of ['jellyfin','emby']){
    const calls=[];const provider=createSourceRequest(kind,{userId:'u',libraryId:'lib'},async spec=>{calls.push(spec);return {TotalRecordCount:19,Items:[{Id:'t',Name:'Song',AlbumId:'a',Album:'Album',RunTimeTicks:1200000000,ArtistItems:[{Id:'r',Name:'Artist'}],Genres:['Rock'],UserData:{IsFavorite:true,PlayCount:3},MediaSources:[{Container:'flac',Size:100,ETag:'source-tag',MediaStreams:[{Type:'Audio',Codec:'flac',SampleRate:96000,BitDepth:24,BitRate:1200000}]}]}]};});
    const r=await provider('search3',{...songParams,songOffset:6});const t=r.data.searchResult3.song[0];
    assert.equal(r.total,19);assert.equal(t.duration,120);assert.equal(t.samplingRate,96000);assert.equal(t.bitRate,1200);assert.equal(t.size,100);assert.equal(t.sourceMediaTag,'source-tag');assert.equal(t.starred,'favorite');assert.deepEqual(t.artists,[{id:'r',name:'Artist'}]);
    assert.equal(calls[0].query.StartIndex,6);assert.equal(calls[0].query.Limit,2);assert.equal(calls[0].query.ParentId,'lib');assert.deepEqual(t.provider_media,{path:'/Audio/t/stream',query:{static:true}});
    await assert.rejects(provider('setRating',{id:'t',rating:5}),{status:501});
    await provider('star',{albumId:'a'});assert.equal(calls.at(-1).path,'/Users/u/FavoriteItems/a');assert.equal(calls.at(-1).method,'POST');
  }
});

test('Jellyfin reads playlist occurrences in server order across capped pages',async()=>{
  const calls=[];
  const audio=(Id,PlaylistItemId)=>({Id,Name:Id,Type:'Audio',PlaylistItemId});
  const rows=[audio('b','one'),audio('a','two'),audio('b','three'),{Id:'video',Type:'Movie',PlaylistItemId:'four'}];
  const provider=createSourceRequest('jellyfin',{userId:'u'},async spec=>{
    calls.push(spec);
    if(spec.path==='/Users/u/Items/list')return {Id:'list',Name:'Playlist'};
    assert.equal(spec.path,'/Playlists/list/Items');assert.equal(spec.query.UserId,'u');
    const start=spec.query.StartIndex;
    return {StartIndex:start,TotalRecordCount:rows.length,Items:rows.slice(start,start+1)};
  });
  const {playlist}=(await provider('getPlaylist',{id:'list'})).data;
  assert.deepEqual(playlist.entry.map(row=>row.id),['b','a','b']);
  assert.equal(playlist.songCount,3);
  assert.deepEqual(calls.slice(1).map(call=>call.query.StartIndex),[0,1,2,3]);
});

test('Jellyfin rejects an incomplete or repeated playlist page before publication',async()=>{
  const first={Id:'a',Name:'First',Type:'Audio',PlaylistItemId:'one'};
  for(const next of [[],[first],[{...first,PlaylistItemId:'two'}]]){
    const provider=createSourceRequest('jellyfin',{userId:'u'},async spec=>{
      if(spec.path==='/Users/u/Items/list')return {Id:'list',Name:'Playlist'};
      const start=spec.query.StartIndex;
      if(!start)return {StartIndex:0,TotalRecordCount:2,Items:[first]};
      return {StartIndex:start,TotalRecordCount:next[0]?.PlaylistItemId==='two'?3:2,Items:next};
    });
    await assert.rejects(provider('getPlaylist',{id:'list'}),/전체 재생목록/);
  }
});

test('Plex tracks retain parent identities, original stream resolution and exact service rating',async()=>{
  const calls=[];const provider=createSourceRequest('plex',{libraryId:'5'},async spec=>{calls.push(spec);return {MediaContainer:{totalSize:40,Metadata:[{ratingKey:'42',title:'Song',parentRatingKey:'8',parentTitle:'Album',grandparentRatingKey:'2',grandparentTitle:'Artist',duration:55000,parentIndex:2,index:4,thumb:'/library/metadata/42/thumb/1',userRating:8,Media:[{container:'flac',Part:[{file:'/music/a.flac',size:99,Stream:[{streamType:2,samplingRate:48000,bitDepth:24}]}]}]}]}};});
  const r=await provider('search3',songParams),t=r.data.searchResult3.song[0];assert.equal(t.albumId,'8');assert.equal(t.artistId,'2');assert.equal(t.duration,55);assert.equal(t.discNumber,2);assert.equal(t.userRating,4);assert.equal(t.coverArt,'/library/metadata/42/thumb/1');assert.deepEqual(t.provider_media,{path:'/library/metadata/42',resolve:'plex',id:'42'});
  await provider('setRating',{id:'42',rating:3});assert.equal(calls.at(-1).query.rating,6);assert.equal(calls.at(-1).method,'PUT');await assert.rejects(provider('star',{id:'42'}),{status:501});
});

test('Plex default music section resolves once and explicit library selection is retained',async()=>{
  const calls=[];const transport=async spec=>{calls.push(spec.path);return spec.path==='/library/sections'?{MediaContainer:{Directory:[{key:'1',type:'movie'},{key:'5',type:'artist'},{key:'8',type:'artist'}]}}:{MediaContainer:{Metadata:[],totalSize:0}};};
  const provider=createSourceRequest('plex',{},transport);await Promise.all([provider('search3',songParams),provider('getAlbumList2',{size:2})]);await provider('getGenres');assert.equal(calls.filter(v=>v==='/library/sections').length,1);assert.ok(calls.includes('/library/sections/5/all'));assert.ok(calls.includes('/library/sections/5/genre'));
  calls.length=0;await createSourceRequest('plex',{libraryId:'8'},transport)('search3',songParams);assert.deepEqual(calls,['/library/sections/8/all']);
  await assert.rejects(createSourceRequest('plex',{},async()=>({MediaContainer:{Directory:[{key:'1',type:'movie'}]}}))('search3',songParams),{status:404});
});

test('Kodi JSON-RPC metadata and RPC failures preserve explicit capability errors',async()=>{
  const calls=[];const provider=createSourceRequest('kodi',{},async spec=>{calls.push(spec);return {result:{limits:{total:9},songs:[{songid:4,title:'Song',albumid:2,album:'Album',artist:['Artist'],artistid:[1],duration:33,track:7,disc:2,userrating:10,file:'/music/song.flac'}]}};});
  const r=await provider('search3',songParams),t=r.data.searchResult3.song[0];assert.equal(r.total,9);assert.equal(t.userRating,5);assert.equal(t.albumId,'album:2');assert.equal(t.id,'song:4');assert.equal(calls[0].body.method,'AudioLibrary.GetSongs');assert.deepEqual(calls[0].body.params.limits,{start:0,end:2});assert.deepEqual(t.provider_media,{path:'/jsonrpc',resolve:'kodi',id:'4'});
  await provider('setRating',{id:'album:2',rating:4});assert.equal(calls.at(-1).body.method,'AudioLibrary.SetAlbumDetails');assert.equal(calls.at(-1).body.params.albumid,2);assert.equal(calls.at(-1).body.params.userrating,8);
  const failed=createSourceRequest('kodi',{},async()=>({error:{code:-32601,message:'Method not found'}}));await assert.rejects(failed('ping'),{status:501});await assert.rejects(provider('getPlaylists'),{status:501});
});

test('Audiobookshelf expands actual audio files into independent playable tracks',async()=>{
  const provider=createSourceRequest('audiobookshelf',{libraryId:'l'},async spec=>spec.path==='/api/libraries/l/items'?{total:1,results:[{id:'book'}]}:{id:'book',media:{metadata:{title:'Book',authorName:'Author'},tracks:[{index:1,title:'Part one',duration:66,metadata:{ino:'100',filename:'01.m4b',ext:'.m4b',size:500}},{index:2,title:'Part two',duration:70,metadata:{ino:'101',filename:'02.m4b',ext:'.m4b'}}]}});
  const album=(await provider('getAlbum',{id:'book'})).data.album;assert.equal(album.songCount,2);assert.equal(album.song[0].id,'book::100');assert.equal(album.song[0].title,'Part one');assert.deepEqual(album.song[0].provider_media,{path:'/s/item/book/01.m4b'});
  const r=await provider('search3',songParams);assert.equal(r.data.searchResult3.song.length,2);await assert.rejects(provider('scrobble',{id:'book::100'}),{status:501});
});

test('Audiobookshelf keeps the exact supplied content URL independently of inode',async()=>{
  const provider=createSourceRequest('audiobookshelf',{libraryId:'library'},async()=>({id:'book',media:{metadata:{title:'Book'},tracks:[{index:1,title:'Part',contentUrl:'/s/item/book/disc%201/part%20one.m4b',metadata:{ino:'88',ext:'.m4b'}}]}}));
  const song=(await provider('getSong',{id:'book::88'})).data.song;assert.deepEqual(song.provider_media,{path:'/s/item/book/disc%201/part%20one.m4b'});assert.equal(song.id,'book::88');
});

test('Kodi album, artist and song IDs cannot collide and preserve actual thumbnail paths',async()=>{
  const calls=[];const provider=createSourceRequest('kodi',{},async spec=>{
    const {method,params}=spec.body;calls.push({method,params});
    if(method==='AudioLibrary.GetSongDetails')return {result:{songdetails:{songid:2,title:'Song',albumid:2,thumbnail:'image://song%20two/'}}};
    if(method==='AudioLibrary.GetAlbumDetails')return {result:{albumdetails:{albumid:2,title:'Album',thumbnail:'image://album%20two/'}}};
    if(method==='AudioLibrary.GetArtistDetails')return {result:{artistdetails:{artistid:2,artist:'Artist',thumbnail:'image://artist%20two/'}}};
    if(method==='AudioLibrary.GetSongs')return {result:{limits:{total:0},songs:[]}};
    if(method==='AudioLibrary.GetAlbums')return {result:{limits:{total:0},albums:[]}};
    return {result:'OK'};
  });
  const song=(await provider('getSong',{id:'song:2'})).data.song,album=(await provider('getAlbum',{id:'album:2'})).data.album,artist=(await provider('getArtist',{id:'artist:2'})).data.artist;
  assert.deepEqual([song.id,album.id,artist.id],['song:2','album:2','artist:2']);
  for(const entity of [song,album,artist])assert.equal(sourceMediaDescriptor('kodi',{},entity.coverArt,true,0).path,'/image/'+encodeURIComponent(entity.coverArt));
  assert.equal(calls.find(v=>v.method==='AudioLibrary.GetAlbumDetails').params.albumid,2);assert.equal(calls.find(v=>v.method==='AudioLibrary.GetArtistDetails').params.artistid,2);assert.equal(song.provider_media.id,'2');
  assert.throws(()=>sourceMediaDescriptor('kodi',{},'album:2',true),{status:501});
});

test('Kodi lyrics consume real lyrics metadata and normalize repeated LRC timestamps',async()=>{
  const provider=createSourceRequest('kodi',{},async spec=>{assert.equal(spec.body.params.songid,2);assert.deepEqual(spec.body.params.properties,['lyrics']);return {result:{songdetails:{lyrics:'[00:01.50][00:03.050]Line\nPlain text'}}};});
  const l=(await provider('getLyricsBySongId',{id:'song:2'})).data.lyricsList.structuredLyrics[0];assert.equal(l.synced,true);assert.deepEqual(l.line,[{start:1500,value:'Line'},{start:3050,value:'Line'}]);
});

const fileFixtures={
  onedrive:{value:[{id:'dir',name:'Album',folder:{}},{id:'song',name:'01.flac',file:{mimeType:'audio/flac'},size:100}]},
  gdrive:{files:[{id:'dir',name:'Album',mimeType:'application/vnd.google-apps.folder'},{id:'song',name:'01.flac',mimeType:'audio/flac',size:'100'}]},
  dropbox:{entries:[{'.tag':'folder',id:'id:dir',name:'Album'},{'.tag':'file',id:'id:song',name:'01.flac',size:100}],has_more:false},
  box:{entries:[{type:'folder',id:'dir',name:'Album'},{type:'file',id:'song',name:'01.flac',size:100}],total_count:2},
  pcloud:{result:0,metadata:{contents:[{isfolder:true,folderid:11,name:'Album'},{isfolder:false,fileid:12,name:'01.flac',size:100}]}}
};
test('all cloud sources browse real directories with minimal filename metadata',async()=>{
  for(const [kind,fixture] of Object.entries(fileFixtures)){
    const calls=[];const provider=createSourceRequest(kind,{name:'Music'},async spec=>{calls.push(spec);return fixture;});
    const r=await provider('getIndexes',{musicFolderId:'remote'}),children=r.data.indexes.child;assert.equal(children.length,2);assert.equal(children[0].isDir,true);assert.equal(children[1].title,'01');assert.equal(children[1].size,100);assert.equal(children[1].artist,'');assert.ok(children[1].provider_media.path.startsWith('/'));assert.equal(calls.length,1);
    assert.deepEqual((await provider('getArtists')).data.artists.index,[]);await assert.rejects(provider('star',{id:'song'}),{status:501});await assert.rejects(provider('getLyricsBySongId',{id:'song'}),{status:501});
  }
});

const dav=`<d:multistatus xmlns:d="DAV:">
<d:response><d:href>/music/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
<d:response><d:href>/music/Album/</d:href><d:propstat><d:prop><d:displayname>Album &amp; Artist</d:displayname><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
<d:response><d:href>/music/01%20song.flac</d:href><d:propstat><d:prop><d:getcontentlength>100</d:getcontentlength><d:getcontenttype>audio/flac</d:getcontenttype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
<d:response><d:href>https://other.example/song.flac</d:href><d:propstat><d:prop/><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
<d:response><d:href>/private/song.flac</d:href><d:propstat><d:prop/><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>
<d:response><d:href>/music/denied.flac</d:href><d:propstat><d:prop/><d:status>HTTP/1.1 403 Forbidden</d:status></d:propstat></d:response></d:multistatus>`;
test('WebDAV successful propstat hrefs stay within selected authority and base path',async()=>{
  const parsed=parseDav(dav,'https://dav.example/music','/');assert.equal(parsed.length,2);assert.equal(parsed[0].name,'Album & Artist');assert.equal(parsed[1].id,'/01%20song.flac');
  const calls=[];const provider=createSourceRequest('webdav',{url:'https://dav.example/music'},async spec=>{calls.push(spec);return dav;});const r=await provider('getIndexes');assert.equal(r.data.indexes.child[1].provider_media.path,'/01%20song.flac');assert.equal(calls[0].method,'PROPFIND');assert.equal(calls[0].headers.Depth,'1');
});

test('cloud continuation paging is bounded and detects repeated cursors',async()=>{
  let calls=0;const provider=createSourceRequest('gdrive',{},async spec=>{calls++;return spec.query.pageToken?{files:[{id:'b',name:'b.flac',mimeType:'audio/flac'}]}:{files:[{id:'a',name:'a.flac',mimeType:'audio/flac'}],nextPageToken:'next'};});assert.equal((await provider('getIndexes')).data.indexes.child.length,2);assert.equal(calls,2);
  const repeated=createSourceRequest('dropbox',{},async()=>({entries:[],has_more:true,cursor:'repeat'}));await assert.rejects(repeated('getIndexes'),/같은 페이지/);
});

test('aborted requests never return normalized data or start another page',async()=>{
  const control=new AbortController();let calls=0;const provider=createSourceRequest('gdrive',{},async()=>{calls++;control.abort();return {files:[],nextPageToken:'next'};});await assert.rejects(provider('getIndexes',{},control.signal),{name:'AbortError'});assert.equal(calls,1);
  await assert.rejects(provider('ping',{},control.signal),{name:'AbortError'});assert.equal(calls,1);
});

test('media descriptors contain service paths only and original covers omit resizing',()=>{
  assert.deepEqual(sourceMediaDescriptor('jellyfin',{},'id',true,0),{path:'/Items/id/Images/Primary'});
  assert.deepEqual(sourceMediaDescriptor('audiobookshelf',{},'book',true,0),{path:'/api/items/book/cover'});
  assert.deepEqual(sourceMediaDescriptor('dropbox',{},'id:track'),{path:'/2/files/download',method:'POST',headers:{'Dropbox-API-Arg':'{"path":"id:track"}'}});
  assert.deepEqual(sourceMediaDescriptor('pcloud',{},'17'),{path:'/getfilelink',query:{fileid:'17'},resolve:'pcloud',id:'17'});
  assert.throws(()=>sourceMediaDescriptor('webdav',{},'//evil.example/file.flac'),{status:400});assert.throws(()=>sourceMediaDescriptor('gdrive',{},'id',true),{status:501});
});
