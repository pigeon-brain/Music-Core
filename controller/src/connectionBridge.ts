import {NativeEndpoint, nativeRequest} from './playback/NativeEndpoint';
export type Connection = {id: string; name: string; url: string; kind: 'core' | 'local' | 'subsonic' | 'files'; username?:string};
export let playerConnection: Connection | null = null;
export type ConnectionsState = {items: Connection[]; activeId: string | null; localSupported: boolean; fileSupported?: boolean;
  startup?: {id: string; phase: 'connecting' | 'failed'; message: string; retryScheduled: boolean} | null};
declare global {interface Window {MusicCoreHost?: {request: <T>(action: string, body?: unknown) => Promise<T>}}}
export function packagedHost() {return !!window.MusicCoreHost || NativeEndpoint.present();}
export function connectionRequest<T>(action: string, body?: unknown): Promise<T> {
  if (window.MusicCoreHost) return window.MusicCoreHost.request<T>(action, body);
  if (NativeEndpoint.present()) return nativeRequest<T>('connections', {action, ...(body as object || {})}, undefined, 60000);
  return Promise.reject(new Error('서버 연결 전환은 설치형 앱에서 지원합니다. 웹에서는 원하는 서버 주소를 직접 여세요.'));
}
export async function restoreConnectionToken() {
  if (!packagedHost()) return;
  try {
    playerConnection = await connectionRequest<Connection | null>('context').catch(()=>null);
    const value = await connectionRequest<{token: string}>('credential');
    if (value.token) sessionStorage.setItem('core-token', value.token);
    else sessionStorage.removeItem('core-token');
  } catch { /* Older adapters keep the existing login flow. */ }
}
