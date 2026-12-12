import {useEffect,useRef,useState} from 'react';
import {eventId} from './listening';
import type {Api} from './playback/types';
export type RetryState='pending'|'unconfirmed'|'queued'|'running'|'complete'|'failed'|'revoked'|'unavailable'|'rejected';
type Receipt={command_id:string;failure_version:string;state:RetryState;created_at:string;checked_at?:string};
type Result={configured:boolean;scope:'engine';receipt:Receipt|null};
const labels:Record<RetryState,string>={pending:'분석 요청 접수 확인 중',unconfirmed:'분석 요청 접수 여부 미확인',queued:'다시 요청한 분석 대기',running:'다시 요청한 분석 진행 중',complete:'다시 요청한 분석 완료',failed:'다시 요청한 분석 실패',revoked:'분석 요청의 작업 기록이 보관 처리됨',unavailable:'요청한 분석 작업 조회 불가',rejected:'분석 요청이 접수되지 않음'};
export function readAnalysisRetry(value:unknown):Result{
 const data=value as Result;
 if(!data||data.scope!=='engine'||typeof data.configured!=='boolean'||!Object.hasOwn(data,'receipt'))throw Error('invalid receipt');
 const r=data.receipt;
 if(r!==null&&(!r||typeof r.command_id!=='string'||!r.command_id||typeof r.failure_version!=='string'||!r.failure_version||!Object.hasOwn(labels,r.state)||!Number.isFinite(Date.parse(r.created_at))))throw Error('invalid receipt');
 return data;
}
export function retryBlocked(receipt:Receipt|null,version:string|undefined,attempted:string|null){
 return !version||((receipt?.failure_version===version||attempted===version)&&!(receipt?.failure_version===version&&receipt.state==='rejected'));
}
export default function AnalysisRetry({api,failureVersion,onChanged}:{api:Api;failureVersion?:string;onChanged:()=>void}){
 const epoch=useRef(0),submitting=useRef(false),attemptId=useRef<string|null>(null);
 useEffect(()=>{epoch.current++;attemptId.current=null;setResult(null);setAttempted(null);setSubmitError('');return()=>{epoch.current++;};},[api]);
 const [result,setResult]=useState<Result|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[refresh,setRefresh]=useState(0),[attempted,setAttempted]=useState<string|null>(null),[submitError,setSubmitError]=useState('');
 useEffect(()=>{const abort=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;setBusy(true);setError('');
  void api<unknown>('/discovery/analysis-retries','GET',undefined,{signal:abort.signal}).then(value=>{if(abort.signal.aborted)return;const data=readAnalysisRetry(value);setResult(data);
   if(data.receipt?.command_id===attemptId.current&&!['pending','unconfirmed','unavailable'].includes(data.receipt.state))setSubmitError('');
   if(data.receipt&&['pending','queued','running'].includes(data.receipt.state))timer=setTimeout(()=>setRefresh(v=>v+1),15000);
  }).catch(()=>{if(!abort.signal.aborted){setResult(null);setError('분석 요청 기록을 확인하지 못했습니다. 연결을 확인한 뒤 상태를 다시 조회하세요.');}}).finally(()=>{if(!abort.signal.aborted)setBusy(false);});
  return()=>{abort.abort();clearTimeout(timer);};
 },[api,failureVersion,refresh]);
 async function submit(){
  if(submitting.current||!failureVersion||busy||!result?.configured||retryBlocked(result.receipt,failureVersion,attempted))return;
  const generation=epoch.current;submitting.current=true;const version=failureVersion,id=eventId();attemptId.current=id;setAttempted(version);setBusy(true);setError('');setSubmitError('');
  try{const data=readAnalysisRetry(await api<unknown>('/discovery/analysis-retries','POST',{command_id:id,failure_version:version}));
   if(generation!==epoch.current)return;
   if(!data.receipt||data.receipt.command_id!==id||data.receipt.failure_version!==version)throw Error('invalid receipt');
   setResult(data);
  }catch{if(generation===epoch.current)setSubmitError('분석 요청 결과를 확인하지 못했습니다. 중복 요청을 막기 위해 새 요청을 보내지 않았습니다. 요청 상태를 다시 확인하세요.');}
  finally{submitting.current=false;if(generation===epoch.current){setBusy(false);onChanged();setRefresh(v=>v+1);}}
 }
 const receipt=result?.receipt,unknown=receipt?.state==='unconfirmed'||receipt?.state==='unavailable'||receipt?.state==='pending';
 return <section className="analysis-retry" aria-label="분석 다시 실행">
  <h3>분석 다시 실행</h3><p>AudioMuse에 설정된 최근 앨범 범위로 엔진 분석을 다시 실행합니다. 특정 곡만 재시도하는 기능이 아닙니다.</p>
  {receipt&&<strong role="status">{labels[receipt.state]}</strong>}
  {unknown&&<p>접수 또는 실행 여부가 확정되지 않았습니다. 새 요청을 반복하지 않고 기존 요청의 상태를 확인합니다.</p>}
  {receipt?.state==='complete'&&<p>요청한 엔진 작업의 완료 기록입니다. 현재 모든 곡의 분석 완료를 뜻하지 않습니다.</p>}
  {(error||submitError)&&<p role="alert">{error||submitError}</p>}
  <div className="row"><button disabled={busy} onClick={()=>setRefresh(v=>v+1)}>분석 요청 상태 확인</button>
   {failureVersion&&<button disabled={busy||!result?.configured||retryBlocked(receipt??null,failureVersion,attempted)} onClick={()=>void submit()}>실패한 분석 다시 실행</button>}</div>
 </section>;
}
