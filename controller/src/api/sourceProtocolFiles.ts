import {abort,encoded,list,page,result,sid,unsupported,type SourceKind,type SourceConfig,type SourceTransport,type SourceMediaSpec} from './sourceProtocol';
import type {ProviderRequest} from './musicProvider';

type Entry={id:string;name:string;folder:boolean;parent?:string;size?:number;created?:string;modified?:string;mime?:string};
const audio=/\.(mp3|flac|m4a|aac|ogg|opus|wav|aiff?|alac|wma|ape|dsf|dff|m4b)$/i;
function isAudio(v:Entry){return !v.folder&&(audio.test(v.name)||v.mime?.startsWith('audio/'));}
function decodeXml(value:string){return value.replace(/&(#x[\da-f]+|#\d+|amp|lt|gt|quot|apos);/gi,(_,entity)=>entity[0]==='#'?String.fromCodePoint(parseInt(entity.slice(entity[1]?.toLowerCase()==='x'?2:1),entity[1]?.toLowerCase()==='x'?16:10)):({amp:'&',lt:'<',gt:'>',quot:'"',apos:"'"} as Record<string,string>)[entity.toLowerCase()]);}
function tag(xml:string,name:string){return decodeXml(xml.match(new RegExp(`<(?:(?:[\\w-]+):)?${name}\\b[^>]*>([\\s\\S]*?)<\\/(?:(?:[\\w-]+):)?${name}\\s*>`,'i'))?.[1]||'');}
/** DAV parser only consumes successful response properties; entities/DTDs are never expanded. */
export function parseDav(xml:string,baseUrl:string,requested:string):Entry[]{
  if(xml.length>8*1024*1024)throw Object.assign(Error('폴더 목록 응답이 너무 큽니다.'),{status:413});
  const base=new URL(baseUrl),basePath=base.pathname.replace(/\/$/,''),requestedPath=basePath+(requested==='/'?'':requested);
  const output:Entry[]=[];
  for(const match of xml.matchAll(/<(?:[\w-]+:)?response\b[^>]*>([\s\S]*?)<\/(?:[\w-]+:)?response\s*>/gi)){
    const block=match[1],href=tag(block,'href');if(!href)continue;const url=new URL(href,base);if(url.origin!==base.origin||url.search||url.hash)continue;
    const path=url.pathname.replace(/\/$/,'');if(path===requestedPath||path===requestedPath.replace(/\/$/,''))continue;
    if(basePath&&path!==basePath&&!path.startsWith(basePath+'/'))continue;
    const id=path.slice(basePath.length)||'/';if(/(?:^|\/)\.{1,2}(?:\/|$)/.test(decodeURIComponent(id)))continue;
    const successful=[...block.matchAll(/<(?:[\w-]+:)?propstat\b[^>]*>([\s\S]*?)<\/(?:[\w-]+:)?propstat\s*>/gi)].filter(m=>/\b200\b/.test(tag(m[1],'status'))).map(m=>m[1]).join('');
    if(!successful)continue;const folder=/<(?:[\w-]+:)?collection\b/i.test(successful);
    output.push({id,name:tag(successful,'displayname')||decodeURIComponent(path.split('/').pop()||''),folder,size:Number(tag(successful,'getcontentlength'))||undefined,mime:tag(successful,'getcontenttype'),modified:tag(successful,'getlastmodified')||undefined});
    if(output.length>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});
  }
  return output;
}
export function fileMediaDescriptor(kind:SourceKind,s:SourceConfig,id:string,art:boolean):SourceMediaSpec {
  if(art)return unsupported(kind,'cover');
  if(kind==='onedrive')return {path:`/v1.0/me/drive/items/${encoded(id)}/content`};
  if(kind==='gdrive')return {path:`/drive/v3/files/${encoded(id)}`,query:{alt:'media'}};
  if(kind==='dropbox')return {path:'/2/files/download',method:'POST',headers:{'Dropbox-API-Arg':JSON.stringify({path:sid(id)})}};
  if(kind==='box')return {path:`/2.0/files/${encoded(id)}/content`};
  if(kind==='pcloud')return {path:'/getfilelink',query:{fileid:sid(id)},resolve:'pcloud',id};
  if(kind==='webdav'){if(!id.startsWith('/')||id.startsWith('//')||/[?#]/.test(id))throw Object.assign(Error('WebDAV 파일 경로를 확인하세요.'),{status:400});return {path:id};}
  return unsupported(kind,'stream');
}
function fileSong(v:Entry){return {id:v.id,title:v.name.replace(audio,''),path:v.name,parent:v.parent||'remote',albumId:v.parent||'remote',album:'',artist:'',suffix:v.name.split('.').pop(),size:v.size,created:v.created,isDir:false};}

export function fileSourceRequest(kind:SourceKind,s:SourceConfig,transport:SourceTransport):ProviderRequest {
  const root=s.rootPath||(kind==='box'||kind==='pcloud'?'0':kind==='webdav'?'/':'root');
  const call=async(path:string,query:Record<string,unknown>={},signal?:AbortSignal,method='GET',body?:unknown,response:'json'|'text'='json',headers?:Record<string,string>)=>{abort(signal);const r=await transport({path,query,method,...(body===undefined?{}:{body}),response,...(headers?{headers}:{})},signal);abort(signal);if(kind==='pcloud'&&r.result)throw Object.assign(Error('pCloud 요청 실패 ('+r.result+').'),{status:r.result===2000?401:502});return r;};
  const entries=async(id:string,signal?:AbortSignal):Promise<Entry[]>=>{
    const out:Entry[]=[],seen=new Set<string>();let cursor:any='',offset=0;
    for(let n=0;n<256;n++){
      abort(signal);let rows:Entry[]=[],next:any='';
      if(kind==='onedrive'){const path=id==='root'?'/v1.0/me/drive/root/children':`/v1.0/me/drive/items/${encoded(id)}/children`;const r=await call(path,{$top:500,...(cursor?{$skipToken:cursor}:{})},signal);rows=list(r.value).map(v=>({id:String(v.id),name:v.name,folder:!!v.folder,mime:v.file?.mimeType,size:v.size,created:v.createdDateTime,modified:v.lastModifiedDateTime,parent:id}));if(r['@odata.nextLink']){const url=new URL(r['@odata.nextLink']);if(url.hostname!=='graph.microsoft.com'||!url.pathname.startsWith('/v1.0/'))throw Error('OneDrive 페이지 경로를 확인하세요.');next=url.searchParams.get('$skiptoken')||url.searchParams.get('$skipToken');if(!next)throw Error('OneDrive 페이지 토큰을 확인하세요.');}}
      else if(kind==='gdrive'){const quoted=id.replace(/\\/g,'\\\\').replace(/'/g,"\\'");const r=await call('/drive/v3/files',{q:`'${quoted}' in parents and trashed = false`,pageSize:500,fields:'nextPageToken,files(id,name,mimeType,size,createdTime,modifiedTime,parents)',...(cursor?{pageToken:cursor}:{})},signal);rows=list(r.files).map(v=>({id:String(v.id),name:v.name,folder:v.mimeType==='application/vnd.google-apps.folder',mime:v.mimeType,size:Number(v.size)||undefined,created:v.createdTime,modified:v.modifiedTime,parent:id}));next=r.nextPageToken;}
      else if(kind==='dropbox'){const r=cursor?await call('/2/files/list_folder/continue',{},signal,'POST',{cursor}):await call('/2/files/list_folder',{},signal,'POST',{path:id==='root'?'':id,recursive:false,limit:500});rows=list(r.entries).map(v=>({id:v.id||v.path_lower,name:v.name,folder:v['.tag']==='folder',size:v.size,modified:v.client_modified,parent:id}));next=r.has_more?r.cursor:'';}
      else if(kind==='box'){const r=await call(`/2.0/folders/${encoded(id)}/items`,{limit:500,offset,fields:'id,type,name,size,created_at,modified_at'},signal);rows=list(r.entries).filter(v=>v.type==='folder'||v.type==='file').map(v=>({id:String(v.id),name:v.name,folder:v.type==='folder',size:v.size,created:v.created_at,modified:v.modified_at,parent:id}));offset+=rows.length;next=offset<Number(r.total_count)?String(offset):'';}
      else if(kind==='pcloud'){const r=await call('/listfolder',{folderid:id,recursive:0},signal);rows=list(r.metadata?.contents).map(v=>({id:String(v.isfolder?v.folderid:v.fileid),name:v.name,folder:!!v.isfolder,size:v.size,created:v.created,modified:v.modified,parent:id}));}
      else if(kind==='webdav'){const r=await call(id,{},signal,'PROPFIND','<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:displayname/><d:resourcetype/><d:getcontentlength/><d:getcontenttype/><d:getlastmodified/></d:prop></d:propfind>','text',{Depth:'1','Content-Type':'application/xml; charset=utf-8'});rows=parseDav(String(r),s.url||'https://webdav.invalid',id).map(v=>({...v,parent:id}));}
      else return unsupported(kind,'folders');
      out.push(...rows);if(out.length>10000)throw Object.assign(Error('폴더 목록이 너무 큽니다.'),{status:413});
      if(!next)return out;if(seen.has(String(next)))throw Error('서버가 같은 페이지를 반복 반환했습니다.');seen.add(String(next));cursor=next;
    }
    throw Object.assign(Error('폴더 페이지가 너무 많습니다.'),{status:413});
  };
  const metadata=async(id:string,signal?:AbortSignal):Promise<Entry>=>{
    if(kind==='onedrive'){const v=await call(`/v1.0/me/drive/items/${encoded(id)}`,{},signal);return {id,name:v.name,folder:!!v.folder,size:v.size,mime:v.file?.mimeType,parent:v.parentReference?.id};}
    if(kind==='gdrive'){const v=await call(`/drive/v3/files/${encoded(id)}`,{fields:'id,name,size,mimeType,parents'},signal);return {id,name:v.name,folder:v.mimeType==='application/vnd.google-apps.folder',size:Number(v.size),mime:v.mimeType,parent:v.parents?.[0]};}
    if(kind==='dropbox'){const v=await call('/2/files/get_metadata',{},signal,'POST',{path:id}),path=v.path_lower||v.path_display||'';return {id,name:v.name,folder:v['.tag']==='folder',size:v.size,parent:path.slice(0,path.lastIndexOf('/'))||'root'};}
    if(kind==='box'){const v=await call(`/2.0/files/${encoded(id)}`,{fields:'id,name,size,parent'},signal);return {id,name:v.name,folder:false,size:v.size,parent:v.parent?.id};}
    if(kind==='pcloud'){const v=(await call('/stat',{fileid:id},signal)).metadata;return {id,name:v.name,folder:!!v.isfolder,size:v.size,parent:String(v.parentfolderid)};}
    if(kind==='webdav'){const at=id.lastIndexOf('/'),parent=id.slice(0,at)||'/';const v=(await entries(parent,signal)).find(v=>v.id===id);if(v)return v;throw Object.assign(Error('파일을 찾을 수 없습니다.'),{status:404});}
    return unsupported(kind,'metadata');
  };
  return async(endpoint,p={},signal)=>{
    if(endpoint==='ping'){await entries(root,signal);return result({});}
    if(endpoint==='getMusicFolders')return result({musicFolders:{musicFolder:[{id:s.libraryId||'remote',name:s.name||kind}]}});
    if(endpoint==='getArtists')return result({artists:{index:[]}}); // Remote files have no parsed embedded tag catalog.
    if(endpoint==='getGenres')return result({genres:{genre:[]}});
    if(endpoint==='getPlaylists')return result({playlists:{playlist:[]}});
    if(endpoint==='getSong'){const v=await metadata(sid(p.id),signal);if(!isAudio(v))throw Object.assign(Error('음원 파일을 찾을 수 없습니다.'),{status:404});return result({song:fileSong(v)});}
    if(endpoint==='getIndexes'||endpoint==='getMusicDirectory'){const id=endpoint==='getIndexes'?root:sid(p.id),rows=await entries(id,signal),child=rows.filter(v=>v.folder||isAudio(v)).map(v=>v.folder?{id:v.id,name:v.name,isDir:true}:fileSong(v));return result(endpoint==='getIndexes'?{indexes:{name:s.name||kind,child}}:{directory:{id,name:id,child}});}
    if(endpoint==='getFolderPage'){const id=String(p.path||root),rows=await entries(id,signal),folders=rows.filter(v=>v.folder),songs=rows.filter(isAudio);return result({folderPage:{name:id,parent_path:id===root?null:'',folders:folders.slice(page(p.folder_offset),page(p.folder_offset)+page(p.folder_limit,100,500)).map(v=>({id:v.id,name:v.name,path:v.id,has_children:true})),items:songs.slice(page(p.offset),page(p.offset)+page(p.limit,100,500)).map(fileSong),total:songs.length,folder_total:folders.length}});}
    if(endpoint==='getAlbum'){const id=sid(p.id),rows=await entries(id,signal),songs=rows.filter(isAudio).map(fileSong);return result({album:{id,name:id,songCount:songs.length,song:songs}});}
    if(endpoint==='getAlbumList2'){if(p.genre)return unsupported(kind,'genre filter');if(p.type==='alphabeticalByArtist')return unsupported(kind,'album artist sort');const rows=(await entries(root,signal)).filter(v=>v.folder).sort((a,b)=>p.type==='newest'?Date.parse(b.created||b.modified||'')-Date.parse(a.created||a.modified||'')||a.name.localeCompare(b.name):a.name.localeCompare(b.name));return result({albumList2:{album:rows.slice(page(p.offset),page(p.offset)+page(p.size,100,500)).map(v=>({id:v.id,name:v.name,songCount:0}))}},rows.length);}
    if(endpoint==='search3'){
      const offset=page(p.songOffset),limit=page(p.songCount,100,500),albumOffset=page(p.albumOffset),albumLimit=page(p.albumCount,20,500),q=String(p.query||'').toLocaleLowerCase(),songs:any[]=[],albums:any[]=[],pending=[root],visited=new Set<string>();let songTotal=0,albumTotal=0;
      while(pending.length){abort(signal);const id=pending.shift()!;if(visited.has(id))continue;visited.add(id);if(visited.size>256)throw Object.assign(Error('파일 탐색 범위가 너무 큽니다. 음악 폴더를 좁혀서 연결하세요.'),{status:413});for(const v of await entries(id,signal)){if(v.folder){if(pending.length>=10000)throw Object.assign(Error('폴더 탐색 범위가 너무 큽니다.'),{status:413});pending.push(v.id);if(!q||v.name.toLocaleLowerCase().includes(q)){if(albumTotal++>=albumOffset&&albums.length<albumLimit)albums.push({id:v.id,name:v.name,songCount:0});}}else if(isAudio(v)&&(!q||v.name.toLocaleLowerCase().includes(q))){if(songTotal++>=offset&&songs.length<limit)songs.push(fileSong(v));}if((!limit||songs.length>=limit)&&(!albumLimit||albums.length>=albumLimit))return result({searchResult3:{song:songs,album:albums,artist:[]}},null);}}
      return result({searchResult3:{song:songs,album:albums,artist:[]}},songTotal);
    }
    return unsupported(kind,endpoint);
  };
}
