import {useEffect, useState} from 'react';
import {Plus, RefreshCw, Server, ChevronDown} from 'lucide-react';
import type {Api} from './playback/types';

type Source = {id:string;name:string;url:string;username:string;enabled:boolean;status:string;last_scan:string|null;scan_report:{added?:number;updated?:number;unchanged?:number;missing?:number}};
type Job = {id:string;library_id:string;status:string;error:string|null;progress:{files_seen?:number}};
export default function RemoteSources({api}:{api:Api}) {
  const [sources,setSources]=useState<Source[]>([]),[jobs,setJobs]=useState<Job[]>([]);
  const [adding,setAdding]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState('');
  const [name,setName]=useState(''),[url,setUrl]=useState(''),[username,setUsername]=useState(''),[password,setPassword]=useState(''),[allowHttp,setAllowHttp]=useState(false);
  const [edit,setEdit]=useState<string|null>(null),[newPassword,setNewPassword]=useState('');
  const refresh=async()=>{const [s,j]=await Promise.all([api<Source[]>('/sources'),api<Job[]>('/scans')]);setSources(s);setJobs(j);};
  useEffect(()=>{let live=true;const load=async()=>{try{const [s,j]=await Promise.all([api<Source[]>('/sources'),api<Job[]>('/scans')]);if(live){setSources(s);setJobs(j);}}catch(e){if(live)setError(e instanceof Error?e.message:'저장소 목록을 불러오지 못했습니다.');}};void load();return()=>{live=false;};},[api]);
  const scanning=jobs.some(job=>sources.some(source=>source.id===job.library_id)&&['queued','running'].includes(job.status));
  useEffect(()=>{if(!scanning)return;const timer=setInterval(()=>void refresh().catch(e=>setError(e.message)),3000);return()=>clearInterval(timer);},[api,scanning]);
  const run=async(work:()=>Promise<void>)=>{setBusy(true);setError('');try{await work();await refresh();}catch(e){setError(e instanceof Error?e.message:'저장소 작업에 실패했습니다.');}finally{setBusy(false);}};
  const statuses:Record<string,string>={queued:'갱신 대기',running:'목록 받는 중',complete:'갱신 완료',failed:'갱신 실패',interrupted:'갱신 중단',not_scanned:'갱신 전'};
  return <section className="settings-card remote-sources">
    <div className="settings-section-title"><h2>Navidrome 음악 저장소</h2><button onClick={()=>setAdding(v=>!v)} disabled={busy}><Plus size={17}/>추가</button></div>
    <p className="settings-note">현재 Core에서 원격 서버의 곡을 검색하고 재생합니다. 음악 폴더를 별도로 연결할 필요가 없습니다. 이 라이브러리의 접근 권한을 받은 Core 사용자도 등록한 계정의 음원을 재생할 수 있습니다.</p>
    {error&&<p role="alert" className="notice error">{error}</p>}
    <div className="connection-list">{sources.map(source=>{
      const job=jobs.find(j=>j.library_id===source.id),active=job&&['queued','running'].includes(job.status);
      return <details className="storage-disclosure remote-storage-card" key={source.id}>
        <summary><Server size={22}/><strong>{source.name}</strong><span className="badge">{source.enabled?(statuses[job?.status||source.status]||source.status):'연결 꺼짐'}</span><ChevronDown size={17} className="disclosure-chevron"/></summary>
        <div className="storage-disclosure-body"><p className="mono small muted">{source.url} · {source.username}</p>{active&&job.progress?.files_seen!==undefined&&<p role="status">받은 곡 {job.progress.files_seen.toLocaleString()}곡</p>}
        {job?.error&&<p role="status">{job.error}</p>}
        {source.last_scan&&<p className="small">최근 갱신 {new Date(source.last_scan).toLocaleString()} · 추가 {source.scan_report.added||0}곡 · 변경 {source.scan_report.updated||0}곡</p>}
        <div className="connection-actions">
          <button disabled={busy||!!active||!source.enabled} onClick={()=>void run(async()=>{await api(`/libraries/${source.id}/scans`,'POST');})}><RefreshCw size={16}/>목록 갱신</button>
          <button disabled={busy||!!active} onClick={()=>void run(async()=>{await api(`/sources/${source.id}`,'PUT',{name:source.name,enabled:!source.enabled});})}>{source.enabled?'연결 끄기':'연결 켜기'}</button>
          <button disabled={busy||!!active} onClick={()=>{setEdit(edit===source.id?null:source.id);setNewPassword('');}}>비밀번호 변경</button>
        </div>
        {edit===source.id&&<form className="connection-form" onSubmit={e=>{e.preventDefault();void run(async()=>{await api(`/sources/${source.id}`,'PUT',{name:source.name,enabled:source.enabled,password:newPassword});setNewPassword('');setEdit(null);});}}><label>새 비밀번호<input type="password" value={newPassword} autoComplete="new-password" onChange={e=>setNewPassword(e.target.value)} required/></label><button disabled={busy}>저장</button></form>}
        <details className="storage-scan-report"><summary>스캔 보고서</summary><pre>{JSON.stringify(source.scan_report,null,2)}</pre></details>
        </div></details>;
    })}</div>
    {adding&&<form className="connection-form" onSubmit={e=>{e.preventDefault();void run(async()=>{await api('/sources/navidrome','POST',{name,url,username,password,allow_http:allowHttp});setPassword('');setAdding(false);});}}>
      <label>저장소 이름<input value={name} maxLength={200} onChange={e=>setName(e.target.value)} required/></label>
      <label>Navidrome 주소<input type="url" value={url} maxLength={2000} autoCapitalize="off" spellCheck={false} placeholder="https://music.example.com" onChange={e=>setUrl(e.target.value)} required/></label>
      <label>계정<input value={username} maxLength={200} autoComplete="username" onChange={e=>setUsername(e.target.value)} required/></label>
      <label>비밀번호<input type="password" value={password} autoComplete="current-password" onChange={e=>setPassword(e.target.value)} required/></label>
      {url.toLowerCase().startsWith('http:')&&<label className="connection-remember"><input type="checkbox" checked={allowHttp} onChange={e=>setAllowHttp(e.target.checked)}/>암호화되지 않은 HTTP 연결 허용 (신뢰할 수 있는 내부 네트워크에서 사용)</label>}
      <button className="primary" disabled={busy}>{busy?'연결 확인 중…':'연결하고 목록 가져오기'}</button>
    </form>}
    <p className="settings-note">원격 서버의 원본과 재생목록은 변경하지 않습니다. 재생 큐·좋아요·평점은 Core에 저장합니다. 원격 음원의 오프라인 보관과 서버로 기록 보내기는 개발 중입니다.</p>
  </section>;
}
