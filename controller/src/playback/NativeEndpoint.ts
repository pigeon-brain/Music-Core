import type { ClaimResult, PlaybackState } from './types';
import {isDirectConnection} from '../connectionBridge';

type Bridge = { postMessage: (message: string) => void; onmessage: ((message: { data: string }) => void) | null };
declare global { interface Window { MusicCoreNativeBridge?: Bridge } }
const pending = new Map<string, { resolve: (value: unknown) => void; reject: (error: Error) => void }>();
let bound: Bridge | undefined;

export function nativeRequest<T>(action: string, body?: unknown, signal?: AbortSignal | null, timeoutMs=15000): Promise<T> {
  if(signal?.aborted) return Promise.reject(signal.reason || new DOMException('Aborted','AbortError'));
  const bridge = window.MusicCoreNativeBridge;
  if (!bridge) return Promise.reject(new Error('네이티브 재생 어댑터가 없습니다.'));
  if (bound !== bridge) {
    bound = bridge;
    bridge.onmessage = message => {
      let result: { id: string; error?: string; status?: number; result?: unknown };
      try { result = JSON.parse(message.data); } catch { return; }
      if (!result || typeof result.id !== 'string') return;
      const call = pending.get(result.id);
      if (!call) return;
      pending.delete(result.id);
      if (result.error) call.reject(Object.assign(new Error(result.error), {status:result.status})); else call.resolve(result.result);
    };
  }
  return new Promise<T>((resolve, reject) => {
    const id = crypto.randomUUID();
    const cleanup=()=>{clearTimeout(timeout);signal?.removeEventListener('abort',abort);pending.delete(id);};
    const cancelTransport=()=>{
      const request = body as {method?:string;path?:string} | undefined;
      const method = request?.method || 'GET';
      if (action === 'document-open' || action === 'document-save' || action === 'document-import' || action === 'document-settings-open') {
        try { bridge.postMessage(JSON.stringify({id:`${id}-cancel`,action:'cancel-document',body:{request_id:id}})); } catch { /* Detached view. */ }
      }
      const path = request?.path || '';
      const readOnlyPost = method === 'POST' && (
        ['/catalog/query', '/discovery/preview', '/playlist-files/preview', '/imports/musicbee/preview', '/imports/navidrome/preview'].includes(path) ||
        /^\/playlists\/[\w-]+\/export-m3u$/.test(path) ||
        /^\/browse\/artists\/[\w-]+\/split-preview(?:\?.*)?$/.test(path) ||
        /^\/libraries\/[\w-]+\/artist-rules\/preview(?:\?.*)?$/.test(path)
      );
      if (action === 'api' && (method === 'GET' || method === 'HEAD' || readOnlyPost)) {
        try { bridge.postMessage(JSON.stringify({id: `${id}-cancel`, action:'cancel-api', body:{request_id:id}})); } catch { /* The detached view may already be closed. */ }
      }
    };
    const abort=()=>{cleanup();reject(signal?.reason || new DOMException('Aborted','AbortError'));cancelTransport();};
    const timeout = setTimeout(() => {cleanup();reject(new Error('기기 응답 시간이 초과됐습니다.'));cancelTransport(); }, timeoutMs);
    signal?.addEventListener('abort',abort,{once:true});
    pending.set(id, { resolve: value => { cleanup(); resolve(value as T); }, reject: error => { cleanup(); reject(error); } });
    try { bridge.postMessage(JSON.stringify({ id, action, body })); }
    catch (error) { pending.get(id)?.reject(error instanceof Error ? error : new Error('네이티브 연결 실패')); pending.delete(id); }
  });
}

/** The Android service continues polling/reporting after this Controller closes. */
export class NativeEndpoint {
  private state: PlaybackState | null = null;
  private revision='';
  private sentQueue:number|undefined;
  private sending=false;
  private constructor(readonly clientId: string, readonly sessionId: string) {}
  static present() { return !!window.MusicCoreNativeBridge; }
  static async connect(token: string) {
    const value = await nativeRequest<{ clientId: string; sessionId: string }>('hello', { token });
    return new NativeEndpoint(value.clientId, value.sessionId);
  }
  owns() { return this.state?.output.id === this.clientId && !!this.state.output.connected; }
  update(state: PlaybackState) {
    this.state = state;
    if(isDirectConnection() && this.owns()) {
      const key=`${state.transport_revision}:${state.output.quality?.version||0}:${state.output.quality?.stream?.limit_kbps||0}`;
      if(key!==this.revision&&!this.sending)void this.sendDirect();
    }
  }
  private async sendDirect(){
    this.sending=true;
    try {
      while(this.state&&this.owns()){
        const state=this.state;
        const key=`${state.transport_revision}:${state.output.quality?.version||0}:${state.output.quality?.stream?.limit_kbps||0}`;
        if(key===this.revision)break;
        // Acknowledged queue versions can be reused by the native service. Keep
        // only the latest pending state when several transport commands arrive.
        const snapshot={...state,queue:state.queue_version!==undefined&&state.queue_version===this.sentQueue?null:state.queue};
        const result=await nativeRequest<{applied?:boolean}>('direct-update',snapshot);
        this.sentQueue=result.applied?state.queue_version:undefined;this.revision=key;
      }
    }catch{this.revision='';this.sentQueue=undefined;}
    finally{this.sending=false;}
  }
  async acceptClaim(result: ClaimResult, requestStarted: number, awaitingPlay=false) {
    if(isDirectConnection()) {this.revision='';this.sentQueue=undefined;this.update(result.session);return;}
    // A large queue must not cross Android's Binder transaction limit. The service fetches it from Core.
    await nativeRequest('claim', { result: { ...result, session: { id: result.session.id, output: result.session.output } }, elapsedMs: Math.max(0, Math.round(performance.now() - requestStarted)), awaitingPlay });
    this.state = result.session;
  }
  async allowAudio() { /* The native service owns audio focus and playback. */ }
  stop() { void nativeRequest(isDirectConnection()?'direct-stop':'stop').catch(() => {}); }
  dispose() { /* Destroying the common UI must not stop the native service. */ }
}

/** The common API client keeps validation and error semantics; Android supplies only the HTTP transport. */
export const nativeTransport: typeof fetch = async (input, init) => {
  const url = String(input);
  if (!url.startsWith('/api/') || url.includes('://')) throw new Error('잘못된 Core API 경로입니다.');
  try {
    const result = await nativeRequest('api', { path: url.slice(4), method: init?.method || 'GET',
      body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined,
      token: new Headers(init?.headers).get('Authorization')?.replace(/^Bearer /, '') || '' },init?.signal,url.startsWith('/api/imports/')?120000:url==='/api/discovery/preview'?45000:15000);
    return Response.json(result);
  } catch (error) {
    const failure = error as Error & {status?:number};
    if (failure.status && failure.status >= 400) return Response.json({detail:failure.message},{status:failure.status});
    throw error;
  }
};
