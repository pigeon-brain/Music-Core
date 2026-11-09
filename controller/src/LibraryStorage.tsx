import {useState} from 'react';
import {ChevronDown, Folder, FolderPlus, Plus, RefreshCw} from 'lucide-react';
import type {Library, ScanJob} from './types';
import type {Api} from './playback/types';
import LibraryDiagnostics from './LibraryDiagnostics';
import ArtistNameRules from './ArtistNameRules';
import {libraryStatus} from './libraryStatus';

type ScanSettings = {interval_seconds:number;scan_on_startup:boolean;schedule_error:string|null};
type Props = {api?:Api;libraries:Library[];admin:boolean;busy:boolean;scanJobs:ScanJob[];scanSettings:ScanSettings|null;
  navidromeConfigured:boolean;scan:(id:string)=>void;add:(value:{name:string;path:string})=>void;
  link:(id:string,verify:boolean)=>void};
const statuses:Record<string,string>={queued:'스캔 대기',running:'스캔 중',complete:'스캔 완료',partial:'일부 파일 확인 필요',failed:'스캔 실패',interrupted:'스캔 중단',not_scanned:'스캔 전'};

export default function LibraryStorage({api,libraries,admin,busy,scanJobs,scanSettings,navidromeConfigured,scan,add,link}:Props) {
  const [draft,setDraft]=useState({name:'음악',path:''});
  const [verify,setVerify]=useState<Record<string,boolean>>({});
  return <div className="storage-libraries">
    <h3>음악 폴더</h3>
    {admin&&scanSettings&&<p className="settings-note">정기 스캔: {scanSettings.interval_seconds?`${scanSettings.interval_seconds/60}분 간격`:'끔'} · 서버 시작 시 스캔: {scanSettings.scan_on_startup?'켬':'끔'}{scanSettings.schedule_error&&` · ${scanSettings.schedule_error}`}</p>}
    {libraries.map(l=>{
      const job=scanJobs.find(j=>j.library_id===l.id);
      const active=job&&['queued','running'].includes(job.status);
      return <details className="storage-disclosure library-card" key={l.id}>
        <summary><Folder size={20}/><strong>{l.name}</strong><span className={`badge ${l.status==='complete'?'good':''}`}>{libraryStatus(l,job)}</span><ChevronDown size={17} className="disclosure-chevron"/></summary>
        <div className="storage-disclosure-body">
          <p className="mono small muted">{l.kind==='navidrome'?'Navidrome 음악 저장소':l.path||'접근 허용된 라이브러리'}</p>
          <p className="small">마지막 스캔: {l.last_scan?new Date(l.last_scan).toLocaleString():'아직 스캔하지 않았습니다'}</p>
          {admin&&<>
            {api&&<LibraryDiagnostics api={api} id={l.id}/>}
            {api&&l.kind!=='navidrome'&&<ArtistNameRules api={api} id={l.id}/>}
            <button disabled={busy||!!active} onClick={()=>scan(l.id)}><RefreshCw size={15}/>다시 스캔</button>
            {job&&<p className="small" role="status">{statuses[job.status]||job.status}{job.status==='running'&&` · 읽은 곡 ${job.progress.files_read??0} · 변경 없음 ${job.progress.unchanged??0} · ${((job.progress.bytes_read??0)/1024**3).toFixed(1)} GiB`}{job.error&&` · ${job.error}`}</p>}
            {navidromeConfigured&&l.kind!=='navidrome'&&<details className="storage-source-link"><summary>Navidrome 원본 곡 연결</summary>
              <label className="small"><input type="checkbox" checked={verify[l.id]??false} onChange={e=>setVerify(v=>({...v,[l.id]:e.target.checked}))}/>중복 경로의 원본도 비교해 연결 (파일을 읽으므로 시간이 걸릴 수 있습니다)</label>
              <button disabled={busy} onClick={()=>link(l.id,verify[l.id]??false)}>Navidrome 정보 연결</button>
            </details>}
            <details className="storage-scan-report"><summary>스캔 보고서</summary><pre>{JSON.stringify(l.scan_report,null,2)}</pre></details>
          </>}
        </div>
      </details>;
    })}
    {!libraries.length&&<p className="settings-note">등록된 음악 폴더가 없습니다.</p>}
    {admin&&<details className="storage-disclosure storage-add-folder"><summary><FolderPlus size={20}/><strong>음악 폴더 추가</strong><ChevronDown size={17} className="disclosure-chevron"/></summary>
      <form className="storage-disclosure-body" onSubmit={e=>{e.preventDefault();add(draft);}}>
        <label>이름<input value={draft.name} onChange={e=>setDraft({...draft,name:e.target.value})} required/></label>
        <label>서버의 음악 폴더<input value={draft.path} onChange={e=>setDraft({...draft,path:e.target.value})} required/></label>
        <button className="primary" disabled={busy}><Plus size={16}/>등록</button>
      </form>
    </details>}
  </div>;
}
