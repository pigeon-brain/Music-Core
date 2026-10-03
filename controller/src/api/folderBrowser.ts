import {CoreApiError} from './client';
import type {ProviderRequest} from './musicProvider';
import type {Track} from '../types';

export type FolderEntry = {id:string;name:string;library_id:string;path:string;has_children:boolean};
export type FolderPage = {library_id:string|null;path:string;name:string;parent_path:string|null;folders:FolderEntry[];items:Track[];total:number;folder_total:number;offset:number;limit:number;folder_offset:number;folder_limit:number};

export function checkFolderAbort(signal?:AbortSignal) {if(signal?.aborted)throw new DOMException('Aborted','AbortError');}
export function withFolderAbort<T>(pending:Promise<T>,signal?:AbortSignal):Promise<T> {
  if(!signal)return pending;
  if(signal.aborted){void pending.catch(()=>{});return Promise.reject(new DOMException('Aborted','AbortError'));}
  return new Promise((resolve,reject)=>{
    const abort=()=>{signal.removeEventListener('abort',abort);reject(new DOMException('Aborted','AbortError'));};
    signal.addEventListener('abort',abort,{once:true});
    pending.then(value=>{signal.removeEventListener('abort',abort);if(signal.aborted)abort();else resolve(value);},error=>{signal.removeEventListener('abort',abort);reject(error);});
  });
}

function pageNumber(query:URLSearchParams,key:string,fallback:number,max:number) {
  if(!query.has(key))return fallback;
  const raw=query.get(key)!,value=Number(raw);
  if(!/^\d+$/.test(raw)||!Number.isSafeInteger(value)||value>max)throw new CoreApiError('폴더 목록 범위를 확인하세요.',400);
  return value;
}
function rows(value:unknown):Record<string,any>[] {return Array.isArray(value)?value:[];}
function opaque(value:unknown):string {return typeof value==='string'||typeof value==='number'?String(value):'';}
function unique(values:Record<string,any>[]) {
  const seen=new Set<string>();
  return values.filter(value=>{const id=opaque(value?.id);if(!id||seen.has(id))return false;seen.add(id);return true;});
}
function folderError(error:unknown):Error {
  if(error instanceof Error&&error.name==='AbortError')return error;
  const status=Number((error as {status?:number})?.status)||502,message=error instanceof Error?error.message:'';
  if([401,403].includes(status))return new CoreApiError('음악 서버 인증 또는 접근 권한을 확인하세요.',status);
  if(status===404||/Subsonic 70\b/i.test(message))return new CoreApiError('폴더를 찾을 수 없습니다.',404);
  if(status===409)return new CoreApiError('음악 폴더에 연결할 수 없습니다.',409);
  if(status===413)return new CoreApiError('폴더 목록 응답이 너무 큽니다.',413);
  if([405,501].includes(status)||/not supported|unsupported|not implemented|지원하지|Subsonic 20\b/i.test(message))return new CoreApiError('이 서버는 폴더 탐색을 지원하지 않습니다.',501);
  if(status===400)return new CoreApiError('폴더 요청을 확인하세요.',400);
  return new CoreApiError('폴더 목록을 불러오지 못했습니다.',502);
}

/** Standard OpenSubsonic folder calls return all immediate children. Keep only
 * the requested normalized page; never walk descendants or build a catalog. */
export class FolderBrowser {
  private pages=new Map<string,{expires:number;value:FolderPage}>();
  constructor(private request:ProviderRequest,private toTrack:(song:Record<string,any>)=>Track,private kind:'subsonic'|'files'='subsonic'){}
  private remember(key:string,value:FolderPage) {
    if(new TextEncoder().encode(JSON.stringify(value)).length<=256*1024){
      for(const [id,page] of this.pages)if(page.expires<=Date.now())this.pages.delete(id);
      this.pages.set(key,{expires:Date.now()+30000,value:structuredClone(value)});
      while(this.pages.size>8)this.pages.delete(this.pages.keys().next().value!);
    }
    return value;
  }
  async browse(query:URLSearchParams,signal?:AbortSignal):Promise<FolderPage> {
    checkFolderAbort(signal);
    const library=opaque(query.get('library_id'))||null,path=opaque(query.get('path'));
    if((path&&!library)||path.length>4096||(library?.length||0)>4096)throw new CoreApiError('음악 폴더와 위치를 확인하세요.',400);
    const offset=pageNumber(query,'offset',0,1000000),limit=pageNumber(query,'limit',100,500);
    const folder_offset=pageNumber(query,'folder_offset',0,1000000),folder_limit=pageNumber(query,'folder_limit',100,500);
    // A changed UI refresh nonce fetches again while retaining the same cache bounds.
    const key=JSON.stringify([library,path,offset,limit,folder_offset,folder_limit,query.get('refresh')||'']);
    const cached=this.pages.get(key);
    if(cached&&cached.expires>Date.now()){this.pages.delete(key);this.pages.set(key,cached);return structuredClone(cached.value);}
    this.pages.delete(key);
    const call=async(endpoint:string,params?:Record<string,unknown>)=>{
      checkFolderAbort(signal);
      try{
        const response=await withFolderAbort(this.request(endpoint,params,signal),signal);
        checkFolderAbort(signal);
        // Platform transports also enforce this limit while reading the body.
        if(new TextEncoder().encode(JSON.stringify(response)).length>16*1024*1024)throw new CoreApiError('폴더 목록 응답이 너무 큽니다.',413);
        return response.data;
      }catch(error){throw folderError(error);}
    };
    if(this.kind==='files'&&library){
      const data=await call('getFolderPage',{library_id:library,path,offset,limit,folder_offset,folder_limit}),page=data.folderPage;
      if(!page||!Array.isArray(page.folders)||!Array.isArray(page.items)||!Number.isSafeInteger(page.total)||page.total<0||!Number.isSafeInteger(page.folder_total)||page.folder_total<0)
        throw new CoreApiError('음악 폴더 목록 응답을 확인하세요.',502);
      checkFolderAbort(signal);
      return this.remember(key,{library_id:library,path,name:opaque(page.name)||'음악 폴더',parent_path:page.parent_path===null?null:opaque(page.parent_path),offset,limit,folder_offset,folder_limit,total:page.total,folder_total:page.folder_total,
        folders:unique(page.folders).slice(0,folder_limit).map(folder=>({id:opaque(folder.id),name:opaque(folder.name)||opaque(folder.id),library_id:library,path:opaque(folder.path),has_children:folder.has_children===true})),
        items:unique(page.items).slice(0,limit).map(song=>({...this.toTrack(song),library_id:library}))});
    }
    let name='음악 폴더',parent_path:string|null=null,rawFolders:Record<string,any>[]=[],songs:Record<string,any>[]=[];
    if(!library){
      const data=await call('getMusicFolders');
      if(!data.musicFolders||typeof data.musicFolders!=='object')throw new CoreApiError('서버가 음악 폴더 목록을 제공하지 않습니다.',501);
      rawFolders=unique(rows(data.musicFolders.musicFolder));
    }else if(!path){
      const data=await call('getIndexes',{musicFolderId:library});
      if(!data.indexes||typeof data.indexes!=='object')throw new CoreApiError('서버가 폴더 탐색을 지원하지 않습니다.',501);
      const indexes=data.indexes;
      rawFolders=unique([...rows(indexes.shortcut),...rows(indexes.index).flatMap(index=>rows(index.artist)),...rows(indexes.child).filter(child=>child.isDir===true)]);
      songs=unique(rows(indexes.child).filter(child=>child.isDir!==true));
      name=opaque(indexes.name)||'음악 폴더';
    }else{
      const data=await call('getMusicDirectory',{id:path});
      const directory=data.directory;
      if(!directory||typeof directory!=='object')throw new CoreApiError('서버가 폴더 내용을 제공하지 않습니다.',501);
      name=opaque(directory.name)||opaque(directory.title)||path;
      parent_path=opaque(directory.parent)||'';
      rawFolders=unique(rows(directory.child).filter(child=>child.isDir===true));
      songs=unique(rows(directory.child).filter(child=>child.isDir!==true));
    }
    checkFolderAbort(signal);
    const value:FolderPage={library_id:library,path,name,parent_path,offset,limit,folder_offset,folder_limit,total:songs.length,folder_total:rawFolders.length,
      folders:rawFolders.slice(folder_offset,folder_offset+folder_limit).map(folder=>({id:opaque(folder.id),name:opaque(folder.name)||opaque(folder.title)||opaque(folder.id),library_id:library||opaque(folder.id),path:library?opaque(folder.id):'',has_children:typeof folder.hasChildren==='boolean'?folder.hasChildren:typeof folder.childCount==='number'?folder.childCount>0:true})),
      items:songs.slice(offset,offset+limit).map(song=>({...this.toTrack(song),library_id:library||'remote'}))};
    return this.remember(key,value);
  }
}
