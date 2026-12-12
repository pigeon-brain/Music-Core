import {useEffect,useState} from 'react';
import {Activity,ChevronDown,RefreshCw} from 'lucide-react';
import type {Api} from './playback/types';
import './analysisStatus.css';
import AnalysisRetry from './AnalysisRetry';
type State='queued'|'running'|'complete'|'failed'|'unknown'|'unavailable';
type Status={configured:boolean;provider:string;scope:'engine';state:State;checked_at:string;reason?:string;progress?:number;failure_version?:string};
const labels:Record<State,string>={queued:'분석 작업 대기',running:'분석 작업 진행 중',complete:'최근 분석 작업 완료',failed:'최근 분석 작업 실패',unknown:'분석 작업 상태 확인 불가',unavailable:'분석 엔진 상태 조회 불가'};
const reasons:Record<string,string>={not_configured:'AudioMuse 연결이 설정되지 않았습니다.',unsupported:'현재 연결은 분석 엔진의 작업 상태 조회를 지원하지 않습니다.',no_analysis_task:'현재 제공되는 작업 기록에서 분석 상태를 확인할 수 없습니다.',provider_unreachable:'분석 엔진에 연결하지 못했습니다. 서버와 네트워크 상태를 확인하세요.',provider_rejected:'분석 엔진이 요청을 거부했습니다. 연결 설정과 인증을 확인하세요.',invalid_response:'분석 엔진의 응답에서 유효한 상태를 확인하지 못했습니다.'};
export default function AnalysisStatus({api,retryAvailable=false}:{api:Api;retryAvailable?:boolean}){
 const [open,setOpen]=useState(false),[data,setData]=useState<Status|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[refresh,setRefresh]=useState(0);
 useEffect(()=>{setData(null);setError('');},[api]);
 useEffect(()=>{
  if(!open)return;
  const abort=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
  setBusy(true);setError('');
  void api<Status>('/discovery/analysis-status','GET',undefined,{signal:abort.signal}).then(value=>{
   if(abort.signal.aborted)return;
   if(value.scope!=='engine'||!Object.prototype.hasOwnProperty.call(labels,value.state))throw new Error('invalid response');
   setData(value);
   if(value.state==='queued'||value.state==='running')timer=setTimeout(()=>setRefresh(v=>v+1),15000);
  }).catch(e=>{if(!abort.signal.aborted){setData(null);setError((e as {status?:number}).status===404?'현재 연결은 분석 작업 상태 조회를 지원하지 않습니다.':(e as {status?:number}).status===401||(e as {status?:number}).status===403?'관리자 연결 상태를 확인하세요.':'분석 작업 상태를 불러오지 못했습니다.');}})
   .finally(()=>{if(!abort.signal.aborted)setBusy(false);});
  return()=>{abort.abort();clearTimeout(timer);};
 },[api,open,refresh]);
 const checked=data?.checked_at&&Number.isFinite(Date.parse(data.checked_at))?new Date(data.checked_at).toLocaleString():null;
 const progress=data&&(data.state==='running'||data.state==='queued')&&typeof data.progress==='number'&&Number.isFinite(data.progress)&&data.progress>=0&&data.progress<=100?data.progress:null;
 const reason=data?.reason&&Object.prototype.hasOwnProperty.call(reasons,data.reason)?reasons[data.reason]:null;
 return <details className="analysis-status" open={open} onToggle={e=>setOpen(e.currentTarget.open)}>
  <summary><Activity size={18}/><strong>AudioMuse 작업 상태</strong><span>{data?labels[data.state]:'펼쳐서 확인'}</span><ChevronDown size={16}/></summary>
  {open&&<div className="analysis-status-body" aria-busy={busy}>
   <p className="analysis-scope">분석 엔진 전체의 작업 상태입니다. 개별 곡의 분석 여부나 현재 라이브러리의 완료율을 뜻하지 않습니다.</p>
   <div className="analysis-status-current"><strong role="status">{data?labels[data.state]:busy?'작업 상태 확인 중…':'상태 확인 필요'}</strong><button type="button" disabled={busy} aria-label="분석 작업 상태 다시 확인" onClick={()=>setRefresh(v=>v+1)}><RefreshCw size={15}/>다시 확인</button></div>
   {error&&<p role="alert">{error}</p>}{reason&&<p>{reason}</p>}
   {progress!==null&&<label className="analysis-progress">작업 진행률 {Math.round(progress)}%<progress max={100} value={progress}/></label>}
   {data?.state==='complete'&&<p>최근 확인된 분석 작업이 완료됐습니다. 이후 추가하거나 변경한 음악의 분석 여부는 별도 확인이 필요합니다.</p>}
   {data?.state==='failed'&&<p>분석 작업이 실패했습니다. 분석 엔진의 작업 내용을 확인하세요.</p>}
   {checked&&<small>확인 시각: {checked}</small>}
   {retryAvailable&&<AnalysisRetry api={api} failureVersion={data?.state==='failed'?data.failure_version:undefined} onChanged={()=>setRefresh(v=>v+1)}/>}
  </div>}
 </details>;
}
