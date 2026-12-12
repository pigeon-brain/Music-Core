import {useEffect,useId,useRef,useState} from 'react';
import {Download,Play,Trash2,RefreshCw} from 'lucide-react';
import type {Api,QueueEntry} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {planRefreshSource,type OfflineAutoFailure,type OfflinePlan,type OfflinePlanStorage} from './api/playerStore';
import {isDirectConnection,packagedHost,playerConnection} from './connectionBridge';
import {display,duration} from './types';
import {formatMiB as mib,formatStorageSize as storageSize} from './offlineStorageSize';
import {rollingLimitsMiB,rollingPlanId} from './api/rollingCache';
import ArtistDialog from './ArtistDialog';
import './playerOffline.css';

type Resume={name:string;track:QueueEntry['track'];position:number;index:number;count:number;available:boolean;error?:string};
type PendingSaveView={status?:'pending'|'partial'|'error'|'auth_required';id:string;name:string;total:number;done:number;error?:string|null};
type State={pending_save?:PendingSaveView|null;plans:OfflinePlan[];used_bytes:number;max_bytes:number;rolling_limit?:number;trim_bytes?:number;plan_storage?:OfflinePlanStorage[];pending:number;history_error?:string|null;resume?:Resume|null;resume_error?:string|null;reclaim_error?:boolean|null;download?:{name:string;total?:number;done?:number;error?:string}|null};
const refreshFailureHint:Record<OfflineAutoFailure,string>={
  storage:'저장 한도와 기기 공간을 확인하세요.',
  source:'서버에서 보관할 곡을 확인하세요.',
  auth:'연결 설정에서 로그인 정보를 확인하세요.',
  connection:'서버 연결을 확인하세요.',
  unknown:'서버 연결과 저장 공간을 확인하세요.',
};
export default function PlayerOfflineView({api,playback}:{api:Api;playback:PlaybackClient}){
  const [value,setValue]=useState<State|null>(null),[error,setError]=useState(''),[busy,setBusy]=useState(false);
  const [refreshing,setRefreshing]=useState<{id:string;action:'refresh'|'redownload'}|null>(null);
  const [removal,setRemoval]=useState<{plan:OfflinePlan;usage?:OfflinePlanStorage}|null>(null);
  const removalOpener=useRef<HTMLButtonElement|null>(null),removalId=useId();
  const [retryingSave,setRetryingSave]=useState(false);
  const downloadAbort=useRef<AbortController|null>(null);
  const readVersion=useRef(0);
  useEffect(()=>{
    const refresh=async()=>{
      const version=++readVersion.current;
      try{const next=await api<State>('/player/offline');if(version===readVersion.current)setValue(next);}
      catch(e){if(version===readVersion.current)setError(e instanceof Error?e.message:'저장 목록 조회 실패');}
    };
    void refresh();
    window.addEventListener('music-core-offline-changed',refresh);
    return()=>{readVersion.current++;window.removeEventListener('music-core-offline-changed',refresh);};
  },[api]);
  const run=async(action:string,body:Record<string,unknown>={},signal?:AbortSignal)=>{
    setBusy(true);setError('');
    try{
      const next=await api<State>('/player/offline','POST',{action,...body},{signal});
      readVersion.current++;setValue(next);return true;
    }catch(e){if(!signal?.aborted)setError(e instanceof Error?e.message:'처리 실패');return false;}finally{setBusy(false);}
  };
  const retryPending=async()=>{
    if(busy||!value?.pending_save)return;
    const abort=new AbortController();downloadAbort.current=abort;setRetryingSave(true);
    try{await run('retry-save',{id:value.pending_save.id},abort.signal);}
    finally{downloadAbort.current=null;setRetryingSave(false);}
  };
  const previewRemoval=async(plan:OfflinePlan,opener:HTMLButtonElement)=>{
    if(busy)return;
    removalOpener.current=opener;setBusy(true);setError('');
    const version=++readVersion.current;
    try{
      const next=await api<State>('/player/offline');
      if(version!==readVersion.current)throw new Error('보관 상태가 변경됐습니다. 다시 확인해 주세요.');
      setValue(next);
      const current=next.plans.find(item=>item.id===plan.id);
      if(!current)throw new Error('이미 해제된 보관 목록입니다.');
      setRemoval({plan:current,usage:next.plan_storage?.find(item=>item.id===plan.id)});
    }catch(e){setError(e instanceof Error?e.message:'보관 상태를 확인하지 못했습니다.');}
    finally{setBusy(false);}
  };
  const confirmRemoval=async()=>{
    if(!removal||busy)return;
    if(await run('remove',{id:removal.plan.id,expected_updated:removal.plan.updated}))setRemoval(null);
  };
  const refreshPlan=async(plan:OfflinePlan,action:'refresh'|'redownload'='refresh')=>{
    const abort=action==='redownload'?new AbortController():null;
    downloadAbort.current=abort;
    setRefreshing({id:plan.id,action});
    const target=abort?{id:plan.id,expected_updated:plan.updated,expected_redownload_id:plan.redownloadId??null}:{id:plan.id};
    try{await run(action,target,abort?.signal);}finally{downloadAbort.current=null;setRefreshing(null);}
  };
  const resumeSaved=async()=>{if(busy)return;setBusy(true);setError('');try{await playback.resumeSaved();}catch(e){setError(e instanceof Error?e.message:'저장곡을 이어서 재생하지 못했습니다.');}finally{setBusy(false);}};
  const direct=isDirectConnection();
  const canRedownload=direct&&playerConnection?.kind!=='files';
  const automaticSupported=packagedHost();
  const resumeId=useId(),resume=!direct&&!playback.state?.device_offline?value?.resume:null;
  const planStorage=new Map(value?.plan_storage?.map(usage=>[usage.id,usage]));
  const length=Number(resume?.track.metadata.duration);
  const resumeProblem=resume?.error|| (resume&&!resume.available?'저장 파일을 확인할 수 없어 이어서 재생할 수 없습니다.':'');
  return <section className="offline-view"><h1>저장된 음악</h1><p className="muted">{direct?'이 기기에 원본을 보관합니다. 같은 서버 계정의 큐·좋아요·별점·재생 기록은 앱을 다시 열어도 유지됩니다.':'이 기기에 확인된 원본을 보관합니다. 연결이 끊기면 현재 곡의 저장 파일로 이어 듣고, 다른 기기의 재생은 변경하지 않습니다.'}</p>
    {error&&!removal&&<p role="alert" className="error">{error}</p>}
    {!value&&!error&&<p role="status">저장된 음악을 불러오는 중…</p>}
    {value?.history_error&&<p role="alert" className="error">재생 기록 저장 실패 · {value.history_error}</p>}
    {value?.reclaim_error&&<p role="status" className="muted">일부 저장 파일을 정리하지 못했습니다. 다음 확인 때 다시 시도합니다.</p>}
    {!direct&&value?.resume_error&&<p role="alert" className="error">마지막 큐 저장 실패 · {value.resume_error}</p>}
    {resume&&<section className="offline-resume" aria-labelledby={`${resumeId}-heading`}>
      <div className="offline-resume-copy">
        <h2 id={`${resumeId}-heading`}>마지막 저장곡 재생</h2>
        <p className="offline-resume-queue muted">{resume.name}</p>
        <strong className="offline-resume-title">{display(resume.track.metadata.title)}</strong>
        <p className="offline-resume-artist muted">{display(resume.track.metadata.artist)}</p>
        <p className="offline-resume-position tabular">{duration(resume.position)}{Number.isFinite(length)&&length>0?` / ${duration(length)}`:''}<span aria-hidden="true"> · </span>{resume.index+1} / {resume.count}곡</p>
        {resumeProblem&&<p className="offline-resume-unavailable" id={`${resumeId}-problem`} role="status">{resumeProblem}</p>}
      </div>
      <div className="offline-resume-actions">
        <button className="primary" disabled={busy||!resume.available} aria-describedby={resumeProblem?`${resumeId}-problem`:undefined} onClick={()=>void resumeSaved()}><Play size={17}/>이어서 재생</button>
        <button disabled={busy} aria-describedby={`${resumeId}-keep`} onClick={()=>void run('forget-resume')}><Trash2 size={16}/>마지막 큐 지우기</button>
        <small className="muted" id={`${resumeId}-keep`}>음악 파일·보관 목록·청취 기록은 유지됩니다.</small>
      </div>
    </section>}
    {value&&<><section className="settings-card"><strong>{mib(value.used_bytes)} / {mib(value.max_bytes)}</strong><div className="row"><label>저장 한도 <select aria-label="오프라인 저장 한도" value={value.max_bytes} disabled={busy} onChange={e=>void run('limit',{bytes:Number(e.target.value)})}>{[512,1024,2048,4096,8192,16384].map(n=><option key={n} value={n*1024**2}>{n} MiB</option>)}</select></label><button disabled={busy} onClick={()=>void run('trim')}>보관하지 않는 파일 정리</button><button disabled={busy} onClick={()=>void run('sync')}><RefreshCw size={16}/>기록 전송 · {value.pending}건</button></div>
    {value.trim_bytes!==undefined&&(!value.download||value.download.error)&&<p className="small muted">정리 시 약 {storageSize(value.trim_bytes)} 확보</p>}
    {value.rolling_limit!==undefined&&<div className="offline-plan-automatic">
      <label>순환 보관 한도 <select value={value.rolling_limit} disabled={busy}
        onChange={event=>void run('rolling-limit',{bytes:Number(event.target.value)})}>
        {rollingLimitsMiB.map(size=><option key={size} value={size*1024**2}>{size} MiB</option>)}
      </select></label>
      <small className="muted">한도를 넘으면 오래전에 순환 보관한 곡부터 해제합니다. 다른 보관 목록이나 재생 큐가 쓰는 파일은 유지합니다.</small>
    </div>}
    {direct&&<small>OpenSubsonic은 정수 별점을 전송합니다. 0.5점 단위 별점은 이 기기에 보존합니다.</small>}
    {automaticSupported&&value.plans.some(planRefreshSource)&&<p className="small muted">자동 갱신은 앱을 열어 둔 동안 실행합니다. 모든 연결을 선택하면 모바일 데이터도 사용할 수 있습니다.</p>}
    {value.download&&<p role="status"><Download size={16}/>{value.download.name} · {value.download.done??0}/{value.download.total??'?'}곡{value.download.error&&` · ${value.download.error}`}</p>}</section>
    {value.pending_save&&<section className="offline-pending-save" aria-label="미완료 보관 다운로드">
      <div className="offline-pending-copy">
        <p className="small muted">{retryingSave?'남은 곡을 받는 중':value.pending_save.status==='auth_required'?'로그인 확인 필요':value.pending_save.status==='pending'?'대기 중인 보관':'완료하지 못한 보관'}</p>
        <h2>{value.pending_save.name}</h2>
        <p role="status" className="tabular">{value.pending_save.done} / {value.pending_save.total||'?'}곡 확인됨</p>
        {value.pending_save.total>0&&<progress aria-label="보관 다운로드 완료 곡" max={value.pending_save.total} value={Math.min(value.pending_save.done,value.pending_save.total)}/>}
        {value.pending_save.error&&!retryingSave&&<p role="status" className="error">{value.pending_save.status==='auth_required'?'연결 설정의 로그인 정보와 보관 권한을 확인한 뒤 다시 시도하세요.':value.pending_save.error}</p>}
        <p className="small muted">완료된 파일은 이어서 사용합니다. 모든 곡을 받은 뒤 보관 목록에 반영하며, 기존 저장곡은 유지됩니다.</p>
      </div>
      <div className="offline-pending-actions">
        {retryingSave?<button onClick={()=>downloadAbort.current?.abort()}>일시 중단</button>:<button className="primary" disabled={busy} onClick={()=>void retryPending()}><Download size={16}/>{value.pending_save.status==='auth_required'?'로그인 확인 후 다시 받기':'남은 곡 다시 받기'}</button>}
        <button disabled={busy} onClick={()=>void run('discard-save',{id:value.pending_save!.id})}>미완료 작업 취소</button>
        <small className="muted">취소해도 이미 보관 중인 목록과 다른 목록의 파일은 유지됩니다.</small>
      </div>
    </section>}
    <div className="offline-plans">{value.plans.map(p=>{
      const rolling=p.id===rollingPlanId;
      const usage=planStorage.get(p.id);
      const retained=usage?usage.stored_bytes-usage.shared_bytes-usage.reclaimable_bytes:0;
      const failed=p.autoRefresh?.failed===true;
      const refreshLabel=failed?'지금 재시도':'새로 고침';
      return <article className="panel" key={p.id}>
      <div className="row between offline-plan-row">
        <div className="offline-plan-copy"><strong>{p.name}</strong><p className="small muted">{p.trackIds.length}곡 · {storageSize(usage?.stored_bytes??p.bytes)}{!rolling&&` · ${p.autoRefresh?'자동 갱신':'수동 보관'}`} · {new Date(p.updated).toLocaleString()}</p>
          {usage&&<p className="small muted">해제 시 약 {storageSize(usage.reclaimable_bytes)} 확보{usage.shared_bytes>0&&` · 다른 목록에 ${storageSize(usage.shared_bytes)} 유지`}{retained>0&&` · 재생 큐나 갱신에 ${storageSize(retained)} 유지`}</p>}
        </div>
        <div className="row offline-plan-actions">
          <button disabled={!p.trackIds.length||busy&&!(direct&&refreshing)} aria-label={`${p.name} 저장곡 재생`} onClick={()=>void (direct?playback.replace({offline_plan_id:p.id}):playback.savedPlan(p.id)).catch(e=>setError(e.message))}><Play size={18}/></button>
          {planRefreshSource(p)&&<button disabled={busy||!!p.redownloadId} aria-label={`${p.name} 보관 목록 ${refreshLabel}`} onClick={()=>void refreshPlan(p)}><RefreshCw size={16}/>{refreshing?.id===p.id&&refreshing.action==='refresh'?'갱신 중…':refreshLabel}</button>}
          <button disabled={busy} aria-label={`${p.name} 보관 해제`} onClick={event=>void previewRemoval(p,event.currentTarget)}><Trash2 size={18}/></button>
        </div>
      </div>
      {planRefreshSource(p)&&automaticSupported&&<div className="offline-plan-automatic">
        <label>자동 갱신 <select aria-label={`${p.name} 자동 갱신 조건`} disabled={busy} value={p.autoRefresh?.mode??'off'}
          onChange={event=>void run('auto-setting',{id:p.id,mode:event.target.value==='off'?null:event.target.value})}>
          <option value="off">끔</option><option value="unmetered">비종량제 연결만</option><option value="online">모든 연결</option>
        </select></label>
        {p.autoRefresh&&<small className="muted" role="status">{failed
          ?`자동 갱신 실패 · 이전 저장곡 유지. ${refreshFailureHint[p.autoRefresh.failure??'unknown']??refreshFailureHint.unknown}`
          :p.autoRefresh.last?`최근 확인 ${new Date(p.autoRefresh.last).toLocaleString()}`:'조건이 맞으면 갱신'}</small>}
      </div>}
      {canRedownload&&!rolling&&p.trackIds.length>0&&<details className="offline-plan-redownload" open={p.redownloadId?true:undefined}>
        <summary aria-label={`${p.name} 원본 다시 받기 설정`}>{p.redownloadId?'원본 다시 받기 대기 중':'원본 다시 받기'}</summary>
        <p className="small muted">서버에서 원본을 다시 받습니다. 완료될 때까지 기존 저장곡을 들을 수 있으며, 두 버전을 함께 보관할 공간이 필요합니다.</p>
        <div className="row offline-plan-actions">
          <button disabled={busy} aria-label={`${p.name} ${p.redownloadId?'원본 계속 받기':'원본 다시 받기 시작'}`} onClick={()=>void refreshPlan(p,'redownload')}><Download size={16}/>{p.redownloadId?'계속 받기':'다시 받기 시작'}</button>
          {refreshing?.id===p.id&&refreshing.action==='redownload'
            ?<button onClick={()=>downloadAbort.current?.abort()}>일시 중단</button>
            :p.redownloadId&&<button disabled={busy} onClick={()=>void run('redownload-cancel',{id:p.id,expected_redownload_id:p.redownloadId})}>받기 취소</button>}
        </div>
      </details>}
      {refreshing?.id===p.id&&<p className="small muted" role="status">{refreshing.action==='redownload'?'기존 저장곡을 유지하며 원본을 다시 받는 중입니다.':'기존 보관 목록을 유지하면서 서버의 변경 사항을 받는 중입니다.'}</p>}
    </article>;})}</div>
    {!value.plans.length&&<p>앨범·재생목록·선택한 곡에서 ‘오프라인 보관’을 누르세요.</p>}</>}
    {removal&&<ArtistDialog className="offline-remove-dialog" titleId={`${removalId}-title`} descriptionId={`${removalId}-description`} saving={busy} opener={removalOpener} close={()=>{if(!busy)setRemoval(null);}}>
      <h2 id={`${removalId}-title`}>보관 목록 해제</h2>
      <p className="offline-remove-name">{removal.plan.name}</p>
      <p id={`${removalId}-description`} className="muted">이 기기의 보관 목록을 해제합니다. 서버의 음악은 유지됩니다.</p>
      {removal.usage?<dl className="offline-remove-impact">
        <div><dt>확보 예상 용량</dt><dd>{storageSize(removal.usage.reclaimable_bytes)}</dd></div>
        {removal.usage.shared_bytes>0&&<div><dt>다른 목록에서 계속 보관</dt><dd>{storageSize(removal.usage.shared_bytes)}</dd></div>}
        {removal.usage.stored_bytes-removal.usage.shared_bytes-removal.usage.reclaimable_bytes>0&&<div><dt>재생 큐·갱신 작업에서 사용 중</dt><dd>{storageSize(removal.usage.stored_bytes-removal.usage.shared_bytes-removal.usage.reclaimable_bytes)}</dd></div>}
      </dl>:<p role="status">확보 용량을 계산할 수 없습니다. 다른 목록과 재생 큐가 사용하는 파일은 유지됩니다.</p>}
      <p className="small muted">파일 사용 상태에 따라 실제 확보 용량이 달라질 수 있습니다.</p>
      {error&&<p role="alert" className="error">{error}</p>}
      {busy&&<p role="status" tabIndex={-1} data-save-status>보관을 해제하는 중…</p>}
      <div className="offline-remove-actions"><button disabled={busy} onClick={()=>setRemoval(null)}>취소</button><button disabled={busy} onClick={()=>void confirmRemoval()}><Trash2 size={16}/>보관 해제</button></div>
    </ArtistDialog>}
  </section>;
}
