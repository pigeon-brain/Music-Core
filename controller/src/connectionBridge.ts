import {NativeEndpoint, nativeRequest} from './playback/NativeEndpoint';
import type {SourceKind,SourceOptions} from './sourceCatalog';
export type Connection = {id: string; name: string; url: string; kind: SourceKind | 'local' | 'files'; username?:string; auth?:'password'|'apiKey'|'token'; source?:SourceOptions};
export let playerConnection: Connection | null = null;
export function isDirectConnection(){return !!playerConnection&&!['core','local'].includes(playerConnection.kind);}
export type ConnectionsState = {items: Connection[]; activeId: string | null; localSupported: boolean; fileSupported?: boolean;
  startup?: {id: string; phase: 'connecting' | 'failed'; message: string; retryScheduled: boolean} | null};
declare global {interface Window {MusicCoreHost?: {request: <T>(action: string, body?: unknown) => Promise<T>}}}
export function packagedHost() {return !!window.MusicCoreHost || NativeEndpoint.present();}
export function connectionRequest<T>(action: string, body?: unknown, signal?:AbortSignal): Promise<T> {
  if(signal?.aborted)return Promise.reject(new DOMException('Aborted','AbortError'));
  if (window.MusicCoreHost) {
    if(action==='source-request'||action==='subsonic-request'){
      return window.MusicCoreHost.request<{result:T}|{error:string;status?:number}>(action,body).then(value=>{
        if(signal?.aborted)throw new DOMException('Aborted','AbortError');
        if('error' in value)throw Object.assign(new Error(value.error),{status:value.status});
        return value.result;
      });
    }
    return window.MusicCoreHost.request<T>(action, body).then(value=>{if(signal?.aborted)throw new DOMException('Aborted','AbortError');return value;});
  }
  if (NativeEndpoint.present()) return nativeRequest<T>('connections', {action, ...(body as object || {})}, signal, 60000);
  return Promise.reject(new Error('서버 연결 전환은 설치형 앱에서 지원합니다. 웹에서는 원하는 서버 주소를 직접 여세요.'));
}
export async function restoreConnectionToken() {
  if (!packagedHost()) return;
  try {
    playerConnection = await connectionRequest<Connection | null>('context').catch(()=>null);
    installSourceArtworkFetch();
    const value = await connectionRequest<{token: string}>('credential');
    if (value.token) sessionStorage.setItem('core-token', value.token);
    else sessionStorage.removeItem('core-token');
  } catch { /* Older adapters keep the existing login flow. */ }
}
let artworkFetchInstalled=false;
function installSourceArtworkFetch(){
  if(artworkFetchInstalled||!playerConnection||['core','local','subsonic','files'].includes(playerConnection.kind))return;
  artworkFetchInstalled=true;
  const original=window.fetch.bind(window);
  window.fetch=async(input,init)=>{
    const url=new URL(input instanceof Request?input.url:String(input),location.href);
    const match=url.pathname.match(/^\/api\/assets\/([^/]+)\/artwork$/);
    if(url.origin!==location.origin||!match||!playerConnection||['core','local','subsonic','files'].includes(playerConnection.kind))return original(input,init);
    const {sourceMediaDescriptor}=await import('./api/sourceProtocol');
    const kind=playerConnection.kind as import('./api/sourceProtocol').SourceKind;
    const size=Number(url.searchParams.get('size')??320);
    const spec=sourceMediaDescriptor(kind,{...playerConnection.source,url:playerConnection.url,name:playerConnection.name},decodeURIComponent(match[1]),true,size);
    const path=`/source-media?spec=${encodeURIComponent(JSON.stringify(spec))}&id=${match[1]}&size=${size}`;
    const options=input instanceof Request?{method:input.method,signal:input.signal,cache:input.cache,headers:input.headers,...init}:init;
    return original(path,options);
  };
}
