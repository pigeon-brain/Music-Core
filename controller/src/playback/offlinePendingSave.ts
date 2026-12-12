import type {PendingSave, PendingSaveRequest, PlayerStore} from '../api/playerStore';
import {offlineDownloadStatus} from './offlineDownloadFailure';

const authMessage='로그인 정보와 보관 권한을 확인하세요.';

export function pendingSaveError(error:unknown,fallback:string){
  const status=offlineDownloadStatus(error);
  return status===401||status===403?authMessage:error instanceof Error?error.message:fallback;
}

export async function withPendingSave<T>(
  store: PlayerStore,
  body: Record<string, unknown>,
  apply: (request: PendingSaveRequest, pending: PendingSave, retry: boolean) => Promise<T>,
) {
  const retry = body.action === 'retry-save';
  let pending: PendingSave;
  if (retry) {
    const existing = await store.pendingSave();
    if (!existing || existing.id !== body.id) throw Error('다시 받을 보관 작업을 찾을 수 없습니다.');
    if (existing.target === undefined) throw Error('이 보관 작업의 원래 대상이 확인되지 않았습니다. 취소한 뒤 새로 요청하세요.');
    pending = existing;
  } else {
    const request: PendingSaveRequest = {action: body.action === 'refresh' ? 'refresh' : 'save',
      id: body.id, name: body.name, source: body.source};
    pending = await store.beginPendingSave(request);
  }
  try {
    if(retry){
      await store.updatePendingSave(pending.id,null);
      window.dispatchEvent(new Event('music-core-offline-changed'));
    }
    return await apply(pending.request, pending, retry);
  } catch (error) {
    const status=offlineDownloadStatus(error);
    const authRequired=status===401||status===403;
    const message=pendingSaveError(error,'보관 다운로드가 중단됐습니다.');
    await store.updatePendingSave(pending.id,message,undefined,authRequired?'auth_required':undefined).catch(()=>{});
    window.dispatchEvent(new Event('music-core-offline-changed'));
    if(authRequired)throw Object.assign(Error(message),{status});
    throw error;
  }
}

export async function pendingSaveSignature(value: unknown) {
  const hash=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(JSON.stringify(value)));
  return Array.from(new Uint8Array(hash), byte=>byte.toString(16).padStart(2,'0')).join('');
}
