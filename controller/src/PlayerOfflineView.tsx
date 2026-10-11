import {useEffect,useState} from 'react';
import {Download,Play,Trash2,RefreshCw} from 'lucide-react';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import type {OfflinePlan} from './api/playerStore';
import {isDirectConnection} from './connectionBridge';

type State={plans:OfflinePlan[];used_bytes:number;max_bytes:number;pending:number;history_error?:string|null;download?:{name:string;total?:number;done?:number;error?:string}|null};
const mib=(n:number)=>`${(n/1024**2).toLocaleString(undefined,{maximumFractionDigits:1})} MiB`;
export default function PlayerOfflineView({api,playback}:{api:Api;playback:PlaybackClient}){
  const [value,setValue]=useState<State|null>(null),[error,setError]=useState(''),[busy,setBusy]=useState(false);
  const refresh=()=>api<State>('/player/offline').then(setValue).catch(e=>setError(e.message));
  useEffect(()=>{void refresh();const changed=()=>void refresh();window.addEventListener('music-core-offline-changed',changed);return()=>window.removeEventListener('music-core-offline-changed',changed);},[api]);
  const run=async(action:string,body:Record<string,unknown>={})=>{setBusy(true);setError('');try{setValue(await api<State>('/player/offline','POST',{action,...body}));}catch(e){setError(e instanceof Error?e.message:'처리 실패');}finally{setBusy(false);}};
  const direct=isDirectConnection();
  return <section className="offline-view"><h1>저장된 음악</h1><p className="muted">{direct?'이 기기에 원본을 보관합니다. 같은 서버 계정의 큐·좋아요·별점·재생 기록은 앱을 다시 열어도 유지됩니다.':'이 기기에 확인된 원본을 보관합니다. 연결이 끊기면 현재 곡의 저장 파일로 이어 듣고, 다른 기기의 재생은 변경하지 않습니다.'}</p>
    {error&&<p role="alert" className="error">{error}</p>}
    {!value&&!error&&<p role="status">저장된 음악을 불러오는 중…</p>}
    {value?.history_error&&<p role="alert" className="error">재생 기록 저장 실패 · {value.history_error}</p>}
    {value&&<><section className="settings-card"><strong>{mib(value.used_bytes)} / {mib(value.max_bytes)}</strong><div className="row"><label>저장 한도 <select aria-label="오프라인 저장 한도" value={value.max_bytes} disabled={busy} onChange={e=>void run('limit',{bytes:Number(e.target.value)})}>{[512,1024,2048,4096,8192,16384].map(n=><option key={n} value={n*1024**2}>{n} MiB</option>)}</select></label><button disabled={busy} onClick={()=>void run('trim')}>보관하지 않는 파일 정리</button><button disabled={busy} onClick={()=>void run('sync')}><RefreshCw size={16}/>기록 전송 · {value.pending}건</button></div>
    {direct&&<small>OpenSubsonic은 정수 별점을 전송합니다. 0.5점 단위 별점은 이 기기에 보존합니다.</small>}
    {value.download&&<p role="status"><Download size={16}/>{value.download.name} · {value.download.done??0}/{value.download.total??'?'}곡{value.download.error&&` · ${value.download.error}`}</p>}</section>
    <div className="offline-plans">{value.plans.map(p=><article className="panel" key={p.id}><div className="row between"><div><strong>{p.name}</strong><p className="small muted">{p.trackIds.length}곡 · {mib(p.bytes)} · {new Date(p.updated).toLocaleString()}</p></div><div className="row"><button disabled={busy} aria-label={`${p.name} 저장곡 재생`} onClick={()=>void (direct?playback.replace({asset_ids:p.trackIds}):playback.savedPlan(p.id)).catch(e=>setError(e.message))}><Play size={18}/></button><button disabled={busy} aria-label={`${p.name} 보관 해제`} onClick={()=>void run('remove',{id:p.id})}><Trash2 size={18}/></button></div></div></article>)}</div>
    {!value.plans.length&&<p>앨범·재생목록·선택한 곡에서 ‘오프라인 보관’을 누르세요.</p>}</>}
  </section>;
}
