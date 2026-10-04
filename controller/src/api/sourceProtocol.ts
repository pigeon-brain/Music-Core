import type {ProviderRequest,SubsonicResult} from './musicProvider';
import {serverSourceRequest,serverMediaDescriptor} from './sourceProtocolServers';
import {fileSourceRequest,fileMediaDescriptor} from './sourceProtocolFiles';

export type SourceKind='plex'|'emby'|'jellyfin'|'audiobookshelf'|'kodi'|'webdav'|'onedrive'|'gdrive'|'dropbox'|'box'|'pcloud';
/** Public configuration only. Authentication is injected by the native transport. */
export type SourceConfig={userId?:string;libraryId?:string;rootPath?:string;region?:string;url?:string;name?:string};
export type SourceRequestSpec={path:string;method?:string;query?:Record<string,unknown>;body?:unknown;response?:'json'|'text';headers?:Record<string,string>};
export type SourceTransport=(spec:SourceRequestSpec,signal?:AbortSignal)=>Promise<any>;
export type SourceMediaSpec=SourceRequestSpec&{resolve?:'pcloud'|'plex'|'kodi'|'audiobookshelf';id?:string};
export class SourceCapabilityError extends Error {readonly status=501;constructor(kind:string,operation:string){super(`${kind}: ${operation} 기능을 제공하지 않습니다.`);this.name='SourceCapabilityError';}}
export function unsupported(kind:string,endpoint:string):never {throw new SourceCapabilityError(kind,endpoint);}
export function abort(signal?:AbortSignal){if(signal?.aborted)throw new DOMException('Aborted','AbortError');}
export function result(data:Record<string,any>,total:number|null=null):SubsonicResult{return {data,total};}
export function list(value:any):any[]{return Array.isArray(value)?value:[];}
export function page(value:unknown,fallback=0,max=1000000){const n=value===undefined?fallback:Number(value);if(!Number.isSafeInteger(n)||n<0||n>max)throw Object.assign(Error('목록 범위를 확인하세요.'),{status:400});return n;}
export function sid(value:unknown){const id=String(value??'');if(!id||id.length>4096||/[\u0000-\u001f]/.test(id))throw Object.assign(Error('소스 항목 ID를 확인하세요.'),{status:400});return id;}
export function encoded(value:unknown){return encodeURIComponent(sid(value));}
export function sourceMediaDescriptor(kind:SourceKind,source:SourceConfig,id:string,art=false,size=320,download=false):SourceMediaSpec {
  sid(id);return ['plex','emby','jellyfin','audiobookshelf','kodi'].includes(kind)?serverMediaDescriptor(kind,source,id,art,size,download):fileMediaDescriptor(kind,source,id,art);
}
export function createSourceRequest(kind:SourceKind,source:SourceConfig,request:SourceTransport):ProviderRequest {
  const adapter=['plex','emby','jellyfin','audiobookshelf','kodi'].includes(kind)?serverSourceRequest(kind,source,request):fileSourceRequest(kind,source,request);
  return async(endpoint,params={},signal)=>{
    abort(signal);const value=await adapter(endpoint,params,signal);abort(signal);
    const attach=(node:any):void=>{if(Array.isArray(node)){for(const child of node)attach(child);return;}if(!node||typeof node!=='object')return;
      if(node.id!==undefined&&node.title!==undefined&&node.name===undefined&&node.isDir!==true&&!node.provider_media)node.provider_media=sourceMediaDescriptor(kind,source,String(node.id));
      for(const [key,child] of Object.entries(node))if(key!=='provider_media')attach(child);
    };attach(value.data);return value;
  };
}
