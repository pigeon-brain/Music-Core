import {abort,encoded,list,page,result,sid,unsupported,type SourceKind,type SourceConfig,type SourceTransport,type SourceMediaSpec} from './sourceProtocol';
import type {ProviderRequest} from './musicProvider';

function itemError(){return Object.assign(Error('소스 항목을 찾을 수 없습니다.'),{status:404});}
function date(value:any){return value?new Date(value).toISOString():undefined;}
export function jellyfinSong(v:any){const media=v.MediaSources?.[0],audio=list(media?.MediaStreams||v.MediaStreams).find(s=>s.Type==='Audio');return {id:String(v.Id),title:v.Name,albumId:v.AlbumId,parent:v.AlbumId,album:v.Album,artist:v.Artists?.[0],artists:list(v.ArtistItems).map(a=>({id:a.Id,name:a.Name})),albumArtists:list(v.AlbumArtists).map(a=>({id:a.Id,name:a.Name})),duration:Number(v.RunTimeTicks||0)/10000000,year:v.ProductionYear,track:v.IndexNumber,discNumber:v.ParentIndexNumber,path:v.Path,suffix:media?.Container||audio?.Codec,bitRate:audio?.BitRate?audio.BitRate/1000:undefined,samplingRate:audio?.SampleRate,bitDepth:audio?.BitDepth,channelCount:audio?.Channels,size:media?.Size,sourceMediaTag:media?.ETag,coverArt:v.ImageTags?.Primary?v.Id:v.AlbumPrimaryImageTag?v.AlbumId:undefined,genres:list(v.Genres).map(name=>({name})),starred:v.UserData?.IsFavorite?'favorite':undefined,userRating:v.UserData?.Rating?Number(v.UserData.Rating)/2:0,playCount:v.UserData?.PlayCount,created:v.DateCreated,played:v.UserData?.LastPlayedDate};}
export function jellyfinAlbum(v:any){return {...jellyfinSong(v),name:v.Name,artist:v.AlbumArtist||v.Artists?.[0],artists:list(v.AlbumArtists).map(a=>({id:a.Id,name:a.Name})),songCount:v.ChildCount||v.RecursiveItemCount||0};}
export function plexSong(v:any){const m=v.Media?.[0],part=m?.Part?.[0],audio=list(part?.Stream).find(s=>s.streamType===2);return {id:String(v.ratingKey),title:v.title,albumId:String(v.parentRatingKey||''),parent:String(v.parentRatingKey||''),album:v.parentTitle,artist:v.grandparentTitle,artistId:v.grandparentRatingKey&&String(v.grandparentRatingKey),duration:Number(v.duration||0)/1000,year:v.year,track:v.index,discNumber:v.parentIndex,path:part?.file,suffix:m?.container||audio?.codec,bitRate:m?.bitrate,samplingRate:audio?.samplingRate,bitDepth:audio?.bitDepth,channelCount:audio?.channels,size:part?.size,coverArt:v.thumb||v.parentThumb||v.grandparentThumb,genres:list(v.Genre).map(g=>({name:g.tag})),userRating:Number(v.userRating||0)/2,playCount:v.viewCount,created:v.addedAt?date(v.addedAt*1000):undefined,played:v.lastViewedAt?date(v.lastViewedAt*1000):undefined};}
export function plexAlbum(v:any){return {...plexSong(v),name:v.title,artist:v.parentTitle,artistId:v.parentRatingKey&&String(v.parentRatingKey),songCount:v.leafCount||0};}
export function kodiSong(v:any){return {id:`song:${v.songid}`,title:v.title||v.label,albumId:v.albumid===undefined?undefined:`album:${v.albumid}`,parent:v.albumid===undefined?undefined:`album:${v.albumid}`,album:v.album,artist:v.artist?.[0],artists:list(v.artistid).map((id,i)=>({id:`artist:${id}`,name:v.artist?.[i]||''})),duration:v.duration,year:v.year,track:v.track,discNumber:v.disc,path:v.file,suffix:v.file?.split('.').pop(),coverArt:v.thumbnail,genres:list(v.genre).map(name=>({name})),userRating:Number(v.userrating||0)/2,playCount:v.playcount};}
export function absAlbum(v:any){const meta=v.media?.metadata||{};return {id:String(v.id),name:meta.title||v.relPath,artist:meta.authorName||meta.authors?.[0]?.name,artists:list(meta.authors).map(a=>({id:a.id,name:a.name})),year:Number(meta.publishedYear)||undefined,songCount:v.media?.numTracks||v.media?.tracks?.length||v.media?.audioFiles?.length||0,duration:v.media?.duration,coverArt:String(v.id),genres:list(meta.genres).map(name=>({name})),created:v.addedAt?date(v.addedAt):undefined};}
export function absSongs(v:any){const a=absAlbum(v);return list(v.media?.tracks||v.media?.audioFiles).map((t,i)=>{
  const relative=t.metadata?.relPath||t.metadata?.filename,content=t.contentUrl||(relative?`/s/item/${encoded(v.id)}/${String(relative).split('/').map(encodeURIComponent).join('/')}`:null);
  if(content&&(!content.startsWith('/')||content.startsWith('//')||content.includes('?')||content.includes('#')))throw Object.assign(Error('Audiobookshelf 음원 경로를 확인하세요.'),{status:502});
  return {id:`${v.id}::${t.metadata?.ino||t.ino||t.index||i+1}`,albumId:String(v.id),parent:String(v.id),title:t.title||t.metadata?.filename||`${a.name} ${i+1}`,album:a.name,artist:a.artist,artists:a.artists,duration:t.duration,track:t.index||i+1,path:relative||content,suffix:t.metadata?.ext?.replace(/^\./,''),size:t.metadata?.size,bitRate:t.bitRate?t.bitRate/1000:undefined,samplingRate:t.sampleRate,coverArt:String(v.id),genres:a.genres,...(content?{provider_media:{path:content}}:{})};
});}

export function serverMediaDescriptor(kind:SourceKind,source:SourceConfig,id:string,art:boolean,size:number,download:boolean):SourceMediaSpec {
  const n=Math.max(32,Math.min(2048,Number(size)||320));
  if(kind==='jellyfin'||kind==='emby')return art?{path:`/Items/${encoded(id)}/Images/Primary`,...(size===0?{}:{query:{maxWidth:n,maxHeight:n}})}:{path:download?`/Items/${encoded(id)}/Download`:`/Audio/${encoded(id)}/stream`,query:{static:true}};
  if(kind==='plex')return art?{path:id.startsWith('/library/')?id:`/library/metadata/${encoded(id)}/thumb`}:{path:`/library/metadata/${encoded(id)}`,resolve:'plex',id};
  if(kind==='kodi'){if(art&&(/^(song|album|artist):/.test(id)||/^\d+$/.test(id)))return unsupported(kind,'cover');return art?{path:`/image/${encodeURIComponent(id)}`}:{path:'/jsonrpc',resolve:'kodi',id:id.startsWith('song:')?id.slice(5):id};}
  if(kind==='audiobookshelf'){const [item]=id.split('::');if(art&&item.startsWith('author:'))return {path:`/api/authors/${encoded(item.slice(7))}/image`,...(size===0?{}:{query:{width:n}})};return art?{path:`/api/items/${encoded(item)}/cover`,...(size===0?{}:{query:{width:n}})}:{path:`/api/items/${encoded(item)}`,query:{expanded:1},resolve:'audiobookshelf',id};}
  return unsupported(kind,'stream');
}

export function serverSourceRequest(kind:SourceKind,s:SourceConfig,transport:SourceTransport):ProviderRequest {
  let plexSection:Promise<string>|undefined;
  const call=async(path:string,query:Record<string,unknown>={},signal?:AbortSignal,method='GET',body?:unknown)=>{abort(signal);const value=await transport({path,query,method,...(body===undefined?{}:{body})},signal);abort(signal);return value;};
  // Calls requesting a complete artist/playlist/album-child collection stay bounded.
  const collect=async(fetchPage:(offset:number)=>Promise<{items:any[];total:number}>)=>{const out:any[]=[],seen=new Set<string>();for(let at=0;at<10000;at+=500){const r=await fetchPage(at),fingerprint=JSON.stringify(r.items.map(v=>v.Id||v.id||v.ratingKey||v.artistid||v.albumid||v.songid));if(r.items.length&&seen.has(fingerprint))throw Error('서버가 같은 페이지를 반복 반환했습니다.');seen.add(fingerprint);out.push(...r.items);if(out.length>=r.total||r.items.length<500)return out;}throw Object.assign(Error('소스 목록이 너무 큽니다. 폴더 또는 검색으로 범위를 좁히세요.'),{status:413});};
  return async(endpoint,p={},signal)=>{
    if(['getAlbumDiscSummaries','getArtistInfo2','getLyrics','createPlaylist','updatePlaylist','deletePlaylist'].includes(endpoint))return unsupported(kind,endpoint);
    if(kind==='jellyfin'||kind==='emby'){
      const uid=sid(s.userId),prefix=`/Users/${encoded(uid)}`;
      const fields='Genres,MediaSources,MediaStreams,DateCreated,Path,ChildCount,RecursiveItemCount';
      const items=async(type:string,offset=0,limit=500,query:Record<string,unknown>={})=>{const r=await call(type==='MusicArtist'?'/Artists':`${prefix}/Items`,{IncludeItemTypes:type,Recursive:true,EnableUserData:true,Fields:fields,StartIndex:offset,Limit:limit,...(type==='MusicArtist'?{UserId:uid}:{}),...(s.libraryId&&type!=='Playlist'?{ParentId:s.libraryId}:{}),...query},signal);return {items:list(r.Items),total:Number(r.TotalRecordCount||0)};};
      const get=async(id:unknown)=>call(`${prefix}/Items/${encoded(id)}`,{},signal);
      if(endpoint==='ping'){await call(`${prefix}`,{},signal);return result({});}
      if(endpoint==='getScanStatus'){const r=await items('Audio',0,0);return result({scanStatus:{count:r.total}});}
      if(endpoint==='search3'){const q={SearchTerm:p.query||'',SortBy:'SortName',SortOrder:'Ascending'};const [songs,albums,artists]=await Promise.all([Number(p.songCount)!==0?items('Audio',page(p.songOffset),page(p.songCount,100,500),q):Promise.resolve({items:[],total:0}),Number(p.albumCount)!==0?items('MusicAlbum',page(p.albumOffset),page(p.albumCount,20,500),q):Promise.resolve({items:[],total:0}),Number(p.artistCount)!==0?items('MusicArtist',page(p.artistOffset),page(p.artistCount,20,500),q):Promise.resolve({items:[],total:0})]);return result({searchResult3:{song:songs.items.map(jellyfinSong),album:albums.items.map(jellyfinAlbum),artist:artists.items.map(v=>({id:v.Id,name:v.Name}))}},songs.total);}
      if(endpoint==='getAlbumList2'){const q:Record<string,unknown>={SortBy:p.type==='newest'?'DateCreated':p.type==='alphabeticalByArtist'?'AlbumArtist,SortName':'SortName',SortOrder:p.type==='newest'?'Descending':'Ascending',...(p.genre?{Genres:p.genre}:{}),...(p.musicFolderId?{ParentId:p.musicFolderId}:{})};const r=await items('MusicAlbum',page(p.offset),page(p.size,100,500),q);return result({albumList2:{album:r.items.map(jellyfinAlbum)}},r.total);}
      if(endpoint==='getSong')return result({song:jellyfinSong(await get(p.id))});
      if(endpoint==='getAlbum'){const v=await get(p.id),children=await collect(at=>items('Audio',at,500,{ParentId:p.id,SortBy:'ParentIndexNumber,IndexNumber,SortName'}));return result({album:{...jellyfinAlbum(v),song:children.map(jellyfinSong)}});}
      if(endpoint==='getArtists'){const rows=await collect(at=>items('MusicArtist',at));return result({artists:{index:[{name:'',artist:rows.map(v=>({id:v.Id,name:v.Name,albumCount:v.AlbumCount||0,coverArt:v.ImageTags?.Primary?v.Id:undefined}))}]}});}
      if(endpoint==='getArtist'){const v=await get(p.id),rows=await collect(at=>items('MusicAlbum',at,500,{ArtistIds:p.id}));return result({artist:{id:v.Id,name:v.Name,albumCount:rows.length,album:rows.map(jellyfinAlbum)}});}
      if(endpoint==='getGenres'){const r=await call('/Genres',{UserId:uid,IncludeItemTypes:'Audio',Recursive:true,Limit:500},signal);return result({genres:{genre:list(r.Items).map(v=>({value:v.Name}))}});}
      if(endpoint==='getMusicFolders'){const r=await call(`${prefix}/Views`,{},signal);return result({musicFolders:{musicFolder:list(r.Items).filter(v=>!v.CollectionType||v.CollectionType==='music').map(v=>({id:v.Id,name:v.Name}))}});}
      if(endpoint==='getIndexes'||endpoint==='getMusicDirectory'){const id=endpoint==='getIndexes'?p.musicFolderId:p.id,r=await call(`${prefix}/Items`,{ParentId:id,Recursive:false,Fields:fields,Limit:10000},signal);if(r.TotalRecordCount>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});const child=list(r.Items).map(v=>v.IsFolder?{id:v.Id,name:v.Name,isDir:true}:{...jellyfinSong(v),isDir:false});return result(endpoint==='getIndexes'?{indexes:{child}}:{directory:{id,name:(await get(id)).Name,child}});}
      if(endpoint==='getPlaylists'){const r=await collect(at=>items('Playlist',at));return result({playlists:{playlist:r.map(v=>({id:v.Id,name:v.Name,songCount:v.ChildCount||0}))}});}
      if(endpoint==='getPlaylist'){
        const v=await get(p.id);
        if(kind==='emby'){
          const rows=await collect(at=>items('Audio',at,500,{ParentId:p.id,Recursive:false}));
          return result({playlist:{id:v.Id,name:v.Name,entry:rows.map(jellyfinSong)}});
        }
        const rows:any[]=[],occurrences=new Set<string>();
        let total:number|undefined;
        do {
          const start=rows.length;
          const value=await call(`/Playlists/${encoded(p.id)}/Items`,{UserId:uid,Fields:fields,EnableUserData:true,StartIndex:start,Limit:500},signal);
          const count=value.TotalRecordCount;
          const page=value.Items;
          if(Number.isSafeInteger(count)&&count>10000)throw Object.assign(Error('소스 목록이 너무 큽니다. 폴더 또는 검색으로 범위를 좁히세요.'),{status:413});
          if(typeof count!=='number'||!Number.isSafeInteger(count)||count<0||(total!==undefined&&total!==count)||!Array.isArray(page)||
            (value.StartIndex!=null&&value.StartIndex!==start)||start+page.length>count||(!page.length&&start<count))
            throw Error('서버에서 전체 재생목록을 받지 못했습니다.');
          for(const item of page){
            const occurrence=item?.PlaylistItemId;
            if(!item?.Id||(occurrence&&occurrences.has(occurrence)))throw Error('서버에서 전체 재생목록을 받지 못했습니다.');
            if(occurrence)occurrences.add(occurrence);
          }
          rows.push(...page);total=count;
        } while(rows.length<total);
        const entry=rows.flatMap(row=>row.Type==='Audio'?[jellyfinSong(row)]:[]);
        return result({playlist:{id:v.Id,name:v.Name,songCount:entry.length,entry}});
      }
      if(endpoint==='star'||endpoint==='unstar'){const ids=list(p.id||p.albumId||p.artistId).length?list(p.id||p.albumId||p.artistId):[p.id||p.albumId||p.artistId];for(const id of ids)await call(`${prefix}/FavoriteItems/${encoded(id)}`,{},signal,endpoint==='star'?'POST':'DELETE');return result({});}
      if(endpoint==='setRating')return unsupported(kind,endpoint); // Likes and numeric 0–5 ratings have different semantics.
      if(endpoint==='scrobble'){await call(`${prefix}/PlayedItems/${encoded(p.id)}`,{},signal,'POST');return result({});}
      if(endpoint==='getLyricsBySongId'){if(kind==='emby')return unsupported(kind,endpoint);const r=await call(`/Audio/${encoded(p.id)}/Lyrics`,{},signal);return result({lyricsList:{structuredLyrics:[{synced:list(r.Lyrics).some(v=>v.Start!==undefined),line:list(r.Lyrics).map(v=>({start:Number(v.Start||0)/10000,value:v.Text}))}]}});}
      return unsupported(kind,endpoint);
    }
    if(kind==='plex'){
      const container=async(path:string,q:Record<string,unknown>={})=>(await call(path,q,signal)).MediaContainer||{};
      const metadata=async(id:unknown)=>{const r=await container(`/library/metadata/${encoded(id)}`);if(!r.Metadata?.[0])throw itemError();return r.Metadata[0];};
      const section=()=>{if(s.libraryId)return Promise.resolve(sid(s.libraryId));return plexSection??=(async()=>{const rows=list((await container('/library/sections')).Directory),first=rows.find(v=>v.type==='artist');if(!first?.key)throw Object.assign(Error('Plex 음악 라이브러리를 찾을 수 없습니다.'),{status:404});return String(first.key);})().catch(error=>{plexSection=undefined;throw error;});};
      const items=async(type:number,offset=0,size=500,q:Record<string,unknown>={})=>{const r=await container(`/library/sections/${encoded(await section())}/all`,{type,'X-Plex-Container-Start':offset,'X-Plex-Container-Size':size,...q});return {items:list(r.Metadata),total:Number(r.totalSize??r.size??0)};};
      if(endpoint==='ping'){await container('/identity');return result({});}
      if(endpoint==='getScanStatus'){const r=await items(10,0,0);return result({scanStatus:{count:r.total}});}
      if(endpoint==='search3'){const q=p.query?{title:p.query}:{};const [song,album,artist]=await Promise.all([Number(p.songCount)!==0?items(10,page(p.songOffset),page(p.songCount,100,500),q):Promise.resolve({items:[],total:0}),Number(p.albumCount)!==0?items(9,page(p.albumOffset),page(p.albumCount,20,500),q):Promise.resolve({items:[],total:0}),Number(p.artistCount)!==0?items(8,page(p.artistOffset),page(p.artistCount,20,500),q):Promise.resolve({items:[],total:0})]);return result({searchResult3:{song:song.items.map(plexSong),album:album.items.map(plexAlbum),artist:artist.items.map(v=>({id:String(v.ratingKey),name:v.title}))}},song.total);}
      if(endpoint==='getAlbumList2'){const r=await items(9,page(p.offset),page(p.size,100,500),{sort:p.type==='newest'?'addedAt:desc':p.type==='alphabeticalByArtist'?'artist.titleSort':'titleSort',...(p.genre?{genre:p.genre}:{})});return result({albumList2:{album:r.items.map(plexAlbum)}},r.total);}
      if(endpoint==='getSong')return result({song:plexSong(await metadata(p.id))});
      if(endpoint==='getAlbum'){const v=await metadata(p.id),r=await container(`/library/metadata/${encoded(p.id)}/children`,{'X-Plex-Container-Size':10000});if(Number(r.totalSize||0)>10000)throw Object.assign(Error('앨범 목록이 너무 큽니다.'),{status:413});return result({album:{...plexAlbum(v),song:list(r.Metadata).map(plexSong)}});}
      if(endpoint==='getArtists'){const rows=await collect(at=>items(8,at));return result({artists:{index:[{name:'',artist:rows.map(v=>({id:String(v.ratingKey),name:v.title,albumCount:v.childCount||0,coverArt:v.thumb}))}]}});}
      if(endpoint==='getArtist'){const v=await metadata(p.id),r=await container(`/library/metadata/${encoded(p.id)}/children`,{'X-Plex-Container-Size':10000});if(Number(r.totalSize||0)>10000)throw Object.assign(Error('아티스트 목록이 너무 큽니다.'),{status:413});return result({artist:{id:String(v.ratingKey),name:v.title,album:list(r.Metadata).map(plexAlbum)}});}
      if(endpoint==='getGenres'){const r=await container(`/library/sections/${encoded(await section())}/genre`);return result({genres:{genre:list(r.Directory).map(v=>({value:v.title}))}});}
      if(endpoint==='getMusicFolders'){const r=await container('/library/sections');return result({musicFolders:{musicFolder:list(r.Directory).filter(v=>v.type==='artist').map(v=>({id:String(v.key),name:v.title}))}});}
      if(endpoint==='getIndexes'){const r=await items(8,0,10000);if(r.total>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});return result({indexes:{child:r.items.map(v=>({id:String(v.ratingKey),name:v.title,isDir:true}))}});}
      if(endpoint==='getMusicDirectory'){const v=await metadata(p.id),r=await container(`/library/metadata/${encoded(p.id)}/children`,{'X-Plex-Container-Size':10000});if(Number(r.totalSize||0)>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});return result({directory:{name:v.title,parent:v.parentRatingKey&&String(v.parentRatingKey),child:list(r.Metadata).map(v=>v.type==='track'?plexSong(v):{id:String(v.ratingKey),name:v.title,isDir:true})}});}
      if(endpoint==='getPlaylists'){const r=await container('/playlists',{playlistType:'audio'});return result({playlists:{playlist:list(r.Metadata).map(v=>({id:String(v.ratingKey),name:v.title,songCount:v.leafCount}))}});}
      if(endpoint==='getPlaylist'){const v=(await container(`/playlists/${encoded(p.id)}`)).Metadata?.[0];if(!v)throw itemError();const r=await container(`/playlists/${encoded(p.id)}/items`,{'X-Plex-Container-Size':10000});if(Number(r.totalSize||0)>10000)throw Object.assign(Error('재생목록이 너무 큽니다.'),{status:413});return result({playlist:{id:String(v.ratingKey),name:v.title,entry:list(r.Metadata).map(plexSong)}});}
      if(endpoint==='setRating'){await call('/:/rate',{key:sid(p.id),identifier:'com.plexapp.plugins.library',rating:Number(p.rating)*2},signal,'PUT');return result({});}
      if(endpoint==='scrobble'){await call('/:/scrobble',{key:sid(p.id),identifier:'com.plexapp.plugins.library'},signal);return result({});}
      return unsupported(kind,endpoint);
    }
    if(kind==='kodi'){
      const rpc=async(method:string,params:Record<string,unknown>={})=>{const r=await call('/jsonrpc',{},signal,'POST',{jsonrpc:'2.0',id:1,method,params});if(r.error)throw Object.assign(Error(r.error.message||'Kodi 요청 실패'),{status:r.error.code===-32601?501:502});return r.result;};
      const songProps=['title','artist','artistid','album','albumid','duration','track','disc','year','file','thumbnail','genre','userrating','playcount'];
      const albumProps=['title','artist','artistid','year','thumbnail','genre','userrating'];
      const numeric=(id:unknown)=>{const raw=sid(id).replace(/^(song|album|artist):/,'');if(!/^\d+$/.test(raw))throw Object.assign(Error('Kodi 항목 ID를 확인하세요.'),{status:400});return Number(raw);};
      const albums=(rows:any[])=>rows.map(v=>({id:`album:${v.albumid}`,name:v.title||v.label,artist:v.artist?.[0],artists:list(v.artistid).map((id,i)=>({id:`artist:${id}`,name:v.artist?.[i]})),year:v.year,coverArt:v.thumbnail,genres:list(v.genre).map(name=>({name})),userRating:Number(v.userrating||0)/2}));
      const query=async(type:'Songs'|'Albums'|'Artists',at:number,count:number,filter?:unknown)=>{const r=await rpc(`AudioLibrary.Get${type}`,{properties:type==='Songs'?songProps:type==='Albums'?albumProps:['thumbnail','genre'],limits:{start:at,end:at+count},sort:{method:'label',order:'ascending'},...(filter?{filter}:{})});return {items:list(r[type.toLowerCase()]),total:r.limits?.total||0};};
      if(endpoint==='ping'){await rpc('JSONRPC.Ping');return result({});}
      if(endpoint==='getScanStatus'){const r=await query('Songs',0,0);return result({scanStatus:{count:r.total}});}
      if(endpoint==='search3'){const filter=p.query?{field:'title',operator:'contains',value:String(p.query)}:undefined;const [song,album,artist]=await Promise.all([Number(p.songCount)!==0?query('Songs',page(p.songOffset),page(p.songCount,100,500),filter):Promise.resolve({items:[],total:0}),Number(p.albumCount)!==0?query('Albums',page(p.albumOffset),page(p.albumCount,20,500),filter):Promise.resolve({items:[],total:0}),Number(p.artistCount)!==0?query('Artists',page(p.artistOffset),page(p.artistCount,20,500),p.query?{field:'artist',operator:'contains',value:String(p.query)}:undefined):Promise.resolve({items:[],total:0})]);return result({searchResult3:{song:song.items.map(kodiSong),album:albums(album.items),artist:artist.items.map(v=>({id:`artist:${v.artistid}`,name:v.artist||v.label}))}},song.total);}
      if(endpoint==='getSong'){const r=await rpc('AudioLibrary.GetSongDetails',{songid:numeric(p.id),properties:songProps});return result({song:kodiSong(r.songdetails)});}
      if(endpoint==='getAlbumList2'){const r=await query('Albums',page(p.offset),page(p.size,100,500),p.genre?{field:'genre',operator:'is',value:p.genre}:undefined);return result({albumList2:{album:albums(r.items)}},r.total);}
      if(endpoint==='getAlbum'){const r=await rpc('AudioLibrary.GetAlbumDetails',{albumid:numeric(p.id),properties:albumProps}),songs=await collect(at=>query('Songs',at,500,{albumid:numeric(p.id)}));return result({album:{...albums([r.albumdetails])[0],songCount:songs.length,song:songs.map(kodiSong)}});}
      if(endpoint==='getArtists'){const r=await collect(at=>query('Artists',at,500));return result({artists:{index:[{name:'',artist:r.map(v=>({id:`artist:${v.artistid}`,name:v.artist||v.label,coverArt:v.thumbnail}))}]}});}
      if(endpoint==='getArtist'){const r=await rpc('AudioLibrary.GetArtistDetails',{artistid:numeric(p.id),properties:['thumbnail']}),a=await collect(at=>query('Albums',at,500,{artistid:numeric(p.id)}));return result({artist:{id:`artist:${numeric(p.id)}`,name:r.artistdetails.artist||r.artistdetails.label,coverArt:r.artistdetails.thumbnail,album:albums(a)}});}
      if(endpoint==='getGenres'){const r=await rpc('AudioLibrary.GetGenres');return result({genres:{genre:list(r.genres).map(v=>({value:v.title||v.label}))}});}
      if(endpoint==='getMusicFolders'){const r=await rpc('Files.GetSources',{media:'music'});return result({musicFolders:{musicFolder:list(r.sources).map(v=>({id:v.file,name:v.label}))}});}
      if(endpoint==='getIndexes'||endpoint==='getMusicDirectory'){const id=String(endpoint==='getIndexes'?p.musicFolderId:p.id),r=await rpc('Files.GetDirectory',{directory:id,media:'music',properties:['title','duration','file'],limits:{start:0,end:10000}});if(r.limits?.total>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});const child=list(r.files).map(v=>v.filetype==='directory'?{id:v.file,name:v.label,isDir:true}:{id:v.file,title:v.title||v.label,path:v.file,duration:v.duration});return result(endpoint==='getIndexes'?{indexes:{child}}:{directory:{name:id,child}});}
      if(endpoint==='getPlaylists')return unsupported(kind,endpoint); // Kodi runtime Playlist.GetPlaylists are player queues, not saved music playlists.
      if(endpoint==='setRating'){const album=String(p.id).startsWith('album:');await rpc(album?'AudioLibrary.SetAlbumDetails':'AudioLibrary.SetSongDetails',{[album?'albumid':'songid']:numeric(p.id),userrating:Number(p.rating)*2});return result({});}
      if(endpoint==='getLyricsBySongId'){
        const r=await rpc('AudioLibrary.GetSongDetails',{songid:numeric(p.id),properties:['lyrics']}),text=String(r.songdetails?.lyrics||'');
        const line=text.split(/\r?\n/).flatMap(value=>{const matches=[...value.matchAll(/\[(\d+):(\d{1,2})(?:[.:](\d{1,3}))?\]/g)];if(!matches.length)return [{value}];const words=value.replace(/\[\d+:\d{1,2}(?:[.:]\d{1,3})?\]/g,'');return matches.map(m=>({start:(Number(m[1])*60+Number(m[2]))*1000+Number((m[3]||'').padEnd(3,'0')),value:words}));});
        const synced=line.some(v=>'start' in v);return result({lyricsList:{structuredLyrics:[{synced,line:synced?line.filter(v=>'start' in v):line}]}});
      }
      return unsupported(kind,endpoint);
    }
    if(kind==='audiobookshelf'){
      const libraries=async()=>list((await call('/api/libraries',{},signal)).libraries);
      const library=async()=>s.libraryId||String((await libraries())[0]?.id||'');
      const items=async(at:number,count:number,query:Record<string,unknown>={})=>{const r=await call(`/api/libraries/${encoded(await library())}/items`,{limit:count,page:Math.floor(at/count),minified:0,sort:'media.metadata.title',...query},signal);return {items:list(r.results),total:Number(r.total||0)};};
      const get=async(id:unknown)=>call(`/api/items/${encoded(id)}`,{expanded:1},signal);
      if(endpoint==='ping'){await call('/api/me',{},signal);return result({});}
      if(endpoint==='getScanStatus'){const r=await call(`/api/libraries/${encoded(await library())}/stats`,{},signal);if(r.numAudioTrack===undefined)return unsupported(kind,endpoint);return result({scanStatus:{count:Number(r.numAudioTrack)}});}
      if(endpoint==='getMusicFolders')return result({musicFolders:{musicFolder:(await libraries()).map(v=>({id:v.id,name:v.name}))}});
      if(endpoint==='getAlbumList2'){
        if(p.genre)return unsupported(kind,'genre filter');const at=page(p.offset),count=page(p.size,100,500)||100,start=at-at%count,query={sort:p.type==='newest'?'addedAt':p.type==='alphabeticalByArtist'?'media.metadata.authorName':'media.metadata.title',desc:p.type==='newest'?1:0},r=await items(start,count,query),rows=r.items.slice(at%count);
        if(rows.length<count&&start+count<r.total)rows.push(...(await items(start+count,count,query)).items.slice(0,count-rows.length));return result({albumList2:{album:rows.map(absAlbum)}},r.total);
      }
      if(endpoint==='getAlbum'){const v=await get(p.id),song=absSongs(v);return result({album:{...absAlbum(v),songCount:song.length,song}});}
      if(endpoint==='getSong'){const [id]=sid(p.id).split('::'),song=absSongs(await get(id)).find(v=>v.id===p.id);if(!song)throw itemError();return result({song});}
      if(endpoint==='search3'){
        const wanted=page(p.songCount,100,500),offset=page(p.songOffset),albumOffset=page(p.albumOffset),albumLimit=page(p.albumCount,20,500),songs:any[]=[],albums:any[]=[],q=String(p.query||'').toLocaleLowerCase();let matched=0,albumMatched=0,done=false,exhausted=false;
        if(!wanted&&!albumLimit)return result({searchResult3:{song:[],album:[],artist:[]}});
        for(let at=0;at<10000&&!done;at+=100){const r=await items(at,100);for(const raw of r.items){abort(signal);const a=absAlbum(raw);
          if(albumLimit&&(!q||String(a.name).toLocaleLowerCase().includes(q)||String(a.artist).toLocaleLowerCase().includes(q))){if(albumMatched++>=albumOffset&&albums.length<albumLimit)albums.push(a);}
          if(wanted&&songs.length<wanted){const v=await get(raw.id);for(const t of absSongs(v)){if(q&&!`${t.title} ${t.album} ${t.artist}`.toLocaleLowerCase().includes(q))continue;if(matched++>=offset&&songs.length<wanted)songs.push(t);}}
          if((!wanted||songs.length>=wanted)&&(!albumLimit||albums.length>=albumLimit)){done=true;break;}
        }if(!done&&at+r.items.length>=r.total){done=true;exhausted=true;}if(!done&&at===9900)throw Object.assign(Error('Audiobookshelf 탐색 범위가 너무 큽니다.'),{status:413});}
        return result({searchResult3:{song:songs,album:albums,artist:[]}},exhausted?matched:null);
      }
      if(endpoint==='getIndexes'){const r=await items(0,500);if(r.total>500)throw Object.assign(Error('라이브러리 목록이 너무 큽니다. 앨범 탐색을 사용하세요.'),{status:413});return result({indexes:{child:r.items.map(v=>({id:v.id,name:absAlbum(v).name,isDir:true}))}});}
      if(endpoint==='getMusicDirectory'){const v=await get(p.id);return result({directory:{id:v.id,name:absAlbum(v).name,child:absSongs(v)}});}
      if(endpoint==='getArtists'){const r=await call(`/api/libraries/${encoded(await library())}/authors`,{},signal);return result({artists:{index:[{name:'',artist:list(r.authors).map(v=>({id:v.id,name:v.name,albumCount:v.numBooks||0,coverArt:v.imagePath?'author:'+v.id:undefined}))}]}});}
      if(endpoint==='getArtist'){const r=await call(`/api/authors/${encoded(p.id)}`,{include:'items',library:await library()},signal);return result({artist:{id:r.id,name:r.name,coverArt:r.imagePath?'author:'+r.id:undefined,album:list(r.libraryItems).map(absAlbum)}});}
      if(endpoint==='getGenres'){const r=await call('/api/genres',{},signal);return result({genres:{genre:list(r.genres).map(value=>({value}))}});}
      if(endpoint==='getPlaylists'){const r=await call('/api/playlists',{},signal);return result({playlists:{playlist:list(r.playlists).map(v=>({id:v.id,name:v.name,songCount:v.items?.length||0}))}});}
      if(endpoint==='getPlaylist'){const r=await call(`/api/playlists/${encoded(p.id)}`,{},signal),entry:any[]=[];for(const v of list(r.items).slice(0,500)){entry.push(...absSongs(v.libraryItem?.media?.tracks?v.libraryItem:await get(v.libraryItemId||v.libraryItem?.id)));}if(list(r.items).length>500)throw Object.assign(Error('재생목록이 너무 큽니다.'),{status:413});return result({playlist:{id:r.id,name:r.name,entry}});}
      return unsupported(kind,endpoint);
    }
    return unsupported(kind,endpoint);
  };
}
