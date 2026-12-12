import type {Api} from './types';
import {offlineDownloadStatus} from './offlineDownloadFailure';
import {NativeEndpoint,nativeRequest} from './NativeEndpoint';
import {browserContext,refreshDesktopContext} from './streamQuality';
import {observePlayerVisibility,playerVisible} from './visibility';
import {connectionRequest,playerConnection} from '../connectionBridge';
import type {OfflineAutoFailure,OfflineAutoMode,OfflinePlan,PlayerStore} from '../api/playerStore';

const minute=60_000;
const refreshInterval=6*60*minute;
const retryInterval=15*minute;
const reservationInterval=60*minute;

export type AutoRefreshJob={plan:OfflinePlan;check:(force?:boolean)=>Promise<void>};
export class OfflineRefreshSourceError extends Error {}

export function offlineRefreshSchedule(enable?:OfflineAutoMode){
  const last=Date.now();
  return {last,next:last+refreshInterval,...(enable?{enable}:{})};
}

function refreshFailure(error:unknown):OfflineAutoFailure{
  const message=error instanceof Error?error.message:'';
  const status=offlineDownloadStatus(error);
  if(status===401||status===403)return 'auth';
  if(error instanceof OfflineRefreshSourceError||status===404)return 'source';
  if(status===507||(error as {name?:string}|null)?.name==='QuotaExceededError'||
    /오프라인 저장 한도를 넘었습니다\.|(?:휴대폰|기기) 저장 공간이 부족합니다\.|\bENOSPC\b/.test(message))return 'storage';
  if(status===408||status>=500&&status<=599)return 'connection';
  return 'unknown';
}

export function offlineAutoMode(value:unknown):OfflineAutoMode|null{
  if(value===null||value==='unmetered'||value==='online')return value;
  throw Error('자동 갱신 조건을 확인하세요.');
}

const online=()=>playerVisible()&&navigator.onLine!==false;
async function offlineNetwork(signal?:AbortSignal){
  if(NativeEndpoint.present())return (await nativeRequest<{network:string}>('direct-offline-network',undefined,signal)).network;
  await refreshDesktopContext();
  let server='';
  // The packaged UI can load from loopback while the music is on a remote server.
  try{server=new URL(playerConnection?.url??'').hostname;}catch{ /* Unknown provider network. */ }
  return browserContext(server).network;
}

export async function refreshNextOfflinePlan(store:PlayerStore,connectionId:string,signal:AbortSignal|undefined,refresh:(job:AutoRefreshJob)=>Promise<void>){
  if(signal?.aborted||!online())return;
  const now=Date.now();
  if(!(await store.plans()).some(p=>p.autoRefresh&&!p.redownloadId&&p.autoRefresh.next<=now))return;
  const network=await offlineNetwork(signal);
  if(signal?.aborted||!online())return;
  const reservation=now+reservationInterval;
  const plan=await store.claimPlanAutoRefresh(network,now,reservation);
  if(!plan?.autoRefresh)return;
  const mode=plan.autoRefresh.mode;
  let checkedAt=-Infinity;
  const check=async(force=false)=>{
    signal?.throwIfAborted();
    if(!online())throw new DOMException('자동 갱신 대기','AbortError');
    if(!force&&performance.now()-checkedAt<1000)return;
    if((await store.plan(plan.id))?.autoRefresh?.next!==reservation||
      (mode==='unmetered'&&await offlineNetwork(signal)!=='unmetered'))throw new DOMException('자동 갱신 대기','AbortError');
    if(playerConnection&&(await connectionRequest<{id:string}|null>('context',undefined,signal))?.id!==connectionId)
      throw new DOMException('소스 연결 변경','AbortError');
    checkedAt=performance.now();
  };
  let result:{last:number;failure?:OfflineAutoFailure}|undefined,delay=refreshInterval;
  try{
    await check();
    await refresh({plan,check});
    result={last:Date.now()};
  }catch(error){
    const deferred=signal?.aborted||error instanceof DOMException&&error.name==='AbortError'||
      mode==='unmetered'&&error instanceof Error&&error.message.endsWith('비종량제 연결을 기다립니다.');
    delay=deferred?minute:retryInterval;
    if(!deferred)result={last:Date.now(),failure:refreshFailure(error)};
  }finally{
    await store.finishPlanAutoRefresh(plan.id,reservation,Date.now()+delay,result);
    window.dispatchEvent(new Event('music-core-offline-changed'));
  }
}

export function startOfflineAutoRefresh(api:Api){
  let running:AbortController|null=null,disposed=false;
  const tick=()=>{
    if(disposed||!online()){running?.abort();return;}
    if(running)return;
    const attempt=new AbortController();
    running=attempt;
    void api('/player/offline','POST',{action:'auto-refresh'},{signal:attempt.signal})
      .catch(()=>{}).finally(()=>{running=null;});
  };
  const unobserve=observePlayerVisibility(tick);
  window.addEventListener('online',tick);
  window.addEventListener('offline',tick);
  window.addEventListener('music-core-offline-auto-configured',tick);
  const interval=setInterval(tick,minute);
  tick();
  return ()=>{
    disposed=true;running?.abort();clearInterval(interval);unobserve();
    window.removeEventListener('online',tick);
    window.removeEventListener('offline',tick);
    window.removeEventListener('music-core-offline-auto-configured',tick);
  };
}
