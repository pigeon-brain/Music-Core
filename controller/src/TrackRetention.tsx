import {useEffect,useState} from 'react';
import type {Api} from './playback/types';
import {nativeRequest} from './playback/NativeEndpoint';
import {formatStorageSize} from './offlineStorageSize';

type Retention={asset_id:string;truncated:boolean;files:{stored_bytes:number;state:string;owners:{plan_id:string;name:string;mode:string}[];reasons:string[]}[]};
const modes:Record<string,string>={manual:'수동 보관',automatic:'자동 갱신',rolling:'순환 캐시',unknown:'보관 방식 미확인'};
const states:Record<string,string>={complete:'저장 완료',partial:'일부 다운로드',missing:'파일 없음',source_reference:'원본 파일 연결'};
const reasons:Record<string,string>={published_plan:'완료된 보관 목록',partial_download:'다운로드 이어받기',draft:'목록 갱신 준비',current_queue:'현재 재생 큐',saved_queue:'저장된 재생 큐',shared_plans:'여러 목록에서 공유',active_use:'현재 사용 중'};
export function validRetention(value:unknown,assetId:string):value is Retention{
 const v=value as Retention;
 return !!v&&v.asset_id===assetId&&typeof v.truncated==='boolean'&&Array.isArray(v.files)&&v.files.length<=100&&v.files.every(f=>
  f&&Number.isFinite(f.stored_bytes)&&f.stored_bytes>=0&&typeof f.state==='string'&&Array.isArray(f.owners)&&f.owners.length<=50&&f.owners.every(o=>o&&typeof o.plan_id==='string'&&typeof o.name==='string'&&typeof o.mode==='string')&&Array.isArray(f.reasons)&&f.reasons.length<=32&&f.reasons.every(r=>typeof r==='string'));
}
export function RetentionSummary({value}:{value:Retention}){
 return <>{!value.files.length?<p>이 기기에서 확인된 보관 파일이 없습니다.</p>:value.files.map((file,i)=><div key={i} className="retention-file">
  <p><strong>{states[file.state]||'파일 상태 미확인'}</strong>{file.state!=='source_reference'&&` · ${formatStorageSize(file.stored_bytes)}`}</p>
  {file.state==='source_reference'&&<p className="small muted">기기에 복사한 파일이 아니라 연결한 원본을 사용합니다.</p>}
  {!!file.owners.length&&<ul>{file.owners.map((owner,j)=><li key={`${owner.plan_id}:${j}`}>{owner.name} · {modes[owner.mode]||modes.unknown}</li>)}</ul>}
  {!!file.reasons.length&&<p className="small muted">{file.reasons.map(reason=>reasons[reason]||'기타 보관 이유').join(' · ')}</p>}
 </div>)}{value.truncated&&<p className="small muted">보관 내역이 많아 일부만 표시합니다.</p>}<p className="small muted">다른 목록이나 재생 큐가 사용하는 파일은 목록 하나를 해제해도 유지될 수 있습니다.</p></>;
}
const unavailableApi:Api=async()=>{throw Error('unsupported');};
export default function TrackRetention({api=unavailableApi,assetId,planId,native=false}:{api?:Api;assetId:string;planId?:string;native?:boolean}){
 const [open,setOpen]=useState(false),[revision,setRevision]=useState(0),[value,setValue]=useState<Retention|null>(null),[error,setError]=useState(''),[loading,setLoading]=useState(false);
 useEffect(()=>{if(!open)return;let active=true;setLoading(true);setValue(null);setError('');
  void(async()=>{
   const state=await(native?nativeRequest<{capabilities?:{offline_track_retention?:boolean}}>('offline',{action:'state'}):api<{capabilities?:{offline_track_retention?:boolean}}>('/player/offline'));
   if(!active)return;
   if(!state.capabilities?.offline_track_retention)throw Error('unsupported');
   const result=await(native?nativeRequest<unknown>('offline',{action:'track-retention',asset_id:assetId,...(planId?{plan_id:planId}:{})}):api<unknown>('/player/offline','POST',{action:'track-retention',asset_id:assetId,...(planId?{plan_id:planId}:{})}));
   if(!active)return;if(!validRetention(result,assetId))throw Error('invalid');setValue(result);
  })().catch(e=>{if(active)setError(e instanceof Error&&e.message==='unsupported'?'현재 연결에서는 보관 이유 조회를 지원하지 않습니다.':'보관 이유를 확인하지 못했습니다. 연결과 로그인 상태를 확인해 주세요.');}).finally(()=>{if(active)setLoading(false);});
  return()=>{active=false;};
 },[api,assetId,planId,native,open,revision]);
 return <details className="track-retention" onToggle={e=>setOpen(e.currentTarget.open)}><summary>이 곡의 보관 이유</summary>{open&&<>
  {loading&&<p role="status">보관 상태를 확인하는 중…</p>}{error&&<p role="alert">{error}</p>}{value&&<RetentionSummary value={value}/>}
  <button disabled={loading} onClick={()=>setRevision(v=>v+1)}>보관 상태 새로고침</button>
 </>}</details>;
}
