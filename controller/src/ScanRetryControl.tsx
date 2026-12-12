import {useEffect,useRef,useState} from 'react';
import type {Api} from './playback/types';
import type {ScanJob} from './types';
import {scanStatusLabel} from './libraryStatus';
const reasons:Record<string,string>={legacy_scope_unknown:'이전 작업의 범위 기록이 없어 그대로 재시도할 수 없습니다. 필요한 범위를 확인하고 새 스캔을 시작하세요.',root_verification_required:'교체 폴더를 다시 검증해야 합니다. 이전 연결 적용을 그대로 반복하지 않습니다.',operation_unsupported:'현재 Core는 이 작업 범위의 재시도를 지원하지 않습니다.',source_changed:'작업 이후 저장소 설정이 바뀌었습니다. 현재 저장소와 스캔 범위를 다시 확인하세요.',already_retried:'이 작업의 재시도가 이미 등록돼 있습니다.'};
const operations:Record<string,string>={full:'전체 음악 스캔',folder:'선택 폴더 스캔',verify_contents:'원본 검증 스캔',root_verify:'교체 폴더 검증',root_apply:'교체 폴더 연결'};
export default function ScanRetryControl({api,job,disabled,submitted}:{api:Api;job:ScanJob;disabled:boolean;submitted:(job:ScanJob)=>void}){
 const [current,setCurrent]=useState<ScanJob|null>(job),[busy,setBusy]=useState(false),[error,setError]=useState('');
 const generation=useRef(0),working=useRef(false);
 useEffect(()=>{setCurrent(job);},[job]);
 useEffect(()=>{generation.current++;working.current=false;setBusy(false);setError('');return()=>{generation.current++;};},[api,job.id]);
 async function request(mode:'retry'|'refresh'|'child'){
  if(working.current||disabled)return;
  if(mode==='retry'&&(!current?.retry?.eligible||!['failed','interrupted'].includes(current.status)||!current.operation||current.operation.kind==='root_apply'||(current.operation.kind==='folder'&&!current.operation.folder_path)))return;
  const target=mode==='child'?current?.retry_job_id:job.id;if(!target)return;
  working.current=true;setBusy(true);setError('');const scope=generation.current;
  try{
   const result=await api<ScanJob>(`/scans/${encodeURIComponent(target)}${mode==='retry'?'/retry':''}`,mode==='retry'?'POST':'GET',mode==='retry'?{}:undefined);
   if(scope!==generation.current)return;
   if(typeof result.id!=='string'||!result.id||(mode!=='retry'&&result.id!==target)||result.library_id!==job.library_id||(mode==='refresh'?result.id!==job.id:result.retry_of!==job.id))throw new Error('invalid scope');
   if(mode==='refresh')setCurrent(result);else submitted(result);
  }catch(e){if(scope===generation.current){setCurrent(null);setError((e as {status?:number}).status===409?'다른 작업이나 저장소 변경으로 재시도하지 못했습니다. 작업 상태를 다시 확인하세요.':'재시도 상태를 확인하지 못했습니다. 작업 상태를 다시 확인하세요.');}}
  finally{if(scope===generation.current){working.current=false;setBusy(false);}}
 }
 const kind=current?.operation?.kind,scope=kind&&(kind!=='folder'||!!current?.operation?.folder_path)&&Object.prototype.hasOwnProperty.call(operations,kind)?operations[kind]:null;
 const reason=current?.retry?.reason&&Object.prototype.hasOwnProperty.call(reasons,current.retry.reason)?reasons[current.retry.reason]:null;
 if(!job.retry&&!job.retry_of&&!job.retry_job_id)return null;
 return <section className="scan-retry-control" aria-label="스캔 재시도" aria-busy={busy}>
  {job.retry_of&&<p role="status">이전 작업의 재시도 결과: {scanStatusLabel(job.status)}</p>}
  {scope&&<p className="small">원래 작업: <strong>{scope}</strong>{kind==='folder'&&current?.operation?.folder_path&&<span className="mono"> · {current.operation.folder_path}</span>}</p>}
  {error&&<p role="alert">{error}</p>}{reason&&<p className="small muted">{reason}</p>}
  {!current?<button disabled={busy||disabled} onClick={()=>void request('refresh')}>작업 상태 다시 확인</button>:current.retry_job_id?<button disabled={busy||disabled} onClick={()=>void request('child')}>기존 재시도 상태 확인</button>:current.retry?.eligible&&['failed','interrupted'].includes(current.status)&&scope&&kind!=='root_apply'&&<><p className="small muted">위 범위를 그대로 다시 실행합니다. 오류 원인을 확인한 뒤 시작하세요.</p><button disabled={busy||disabled} onClick={()=>void request('retry')}>{busy?'재시도 등록 중…':'같은 범위로 재시도'}</button></>}
 </section>;
}
