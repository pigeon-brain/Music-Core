import {useState} from 'react';
import {ChevronDown, Folder, FolderPlus, Plus, RefreshCw} from 'lucide-react';
import type {Library, ScanJob, ScanSettings} from './types';
import type {Api} from './playback/types';
import LibraryDiagnostics from './LibraryDiagnostics';
import ArtistNameRules from './ArtistNameRules';
import ScanFailureNotice from './ScanFailureNotice';
import ScanRetryControl from './ScanRetryControl';
import AutoScanStatus from './AutoScanStatus';
import {isActiveScan,libraryStatus,scanStatusLabel,scanProgressLabel} from './libraryStatus';

type Props = {retrySubmitted?:(job:ScanJob)=>void;api?:Api;libraries:Library[];admin:boolean;busy:boolean;scanJobs:ScanJob[];scanSettings:ScanSettings|null;
  navidromeConfigured:boolean;scan:(id:string,verifyContents?:boolean)=>void;canVerifyContents?:boolean;
  add:(value:{name:string;path:string})=>void;pickLocalFolder?:()=>void;
  link:(id:string,verify:boolean)=>void;recoverRoot?:(id:string,verificationID?:string)=>void};

export default function LibraryStorage({retrySubmitted,api,libraries,admin,busy,scanJobs,scanSettings,navidromeConfigured,scan,canVerifyContents,add,pickLocalFolder,link,recoverRoot}:Props) {
  const [draft,setDraft]=useState({name:'음악',path:''});
  const [verify,setVerify]=useState<Record<string,boolean>>({});
  return <div className="storage-libraries">
    <h3>음악 폴더</h3>
    {admin&&scanSettings&&<p className="settings-note">정기 스캔: {scanSettings.interval_seconds?`${scanSettings.interval_seconds/60}분 간격`:'끔'} · 서버 시작 시 스캔: {scanSettings.scan_on_startup?'켬':'끔'}{scanSettings.schedule_error&&` · ${scanSettings.schedule_error}`}</p>}
    {libraries.map(l=>{
      const job=scanJobs.find(j=>j.library_id===l.id);
      const active=isActiveScan(job);
      const recoveryScan=!!job&&scanJobs.some(prior=>prior.library_id===l.id&&prior.progress.follow_up_scan_id===job.id);
      const disconnected=l.kind!=='navidrome'&&l.status==='unavailable';
      const verifyOriginal=canVerifyContents&&l.kind!=='navidrome'&&l.last_scan?()=>scan(l.id,true):undefined;
      const progress=job?.progress;
      const recovery=progress?.recovery;
      const operationLabel=recovery?(recovery==='verify'?'교체 폴더 검증':'교체 폴더 연결'):
        recoveryScan?'교체 폴더 복구 스캔':progress?.folder_path?`폴더 스캔 · ${progress.folder_path}`:progress?.verify_contents?'원본 검증 스캔':'';
      const verificationReady=job?.status==='complete'&&recovery==='verify'&&progress?.eligible;
      const applied=job?.status==='complete'&&recovery==='apply'&&progress?.applied;
      const failure=job?.status==='failed'?progress?.message:undefined;
      const scanError=recovery?failure||job?.error:job?.error||failure;
      const diagnosticKey=JSON.stringify([l.last_scan,l.status,job?.id,job?.status]);
      return <details className="storage-disclosure library-card" key={l.id}>
        <summary><Folder size={20}/><strong>{l.name}</strong><span className={`badge ${libraryStatus(l,job)===scanStatusLabel('complete')?'good':''}`}>{libraryStatus(l,job)}</span><ChevronDown size={17} className="disclosure-chevron"/></summary>
        <div className="storage-disclosure-body">
          <p className="mono small muted">{l.kind==='navidrome'?'Navidrome 음악 저장소':l.path||'접근 허용된 라이브러리'}</p>
          <p className="small">마지막 스캔: {l.last_scan?new Date(l.last_scan).toLocaleString():'아직 스캔하지 않았습니다'}</p>
          <p className="small">마지막 전체 스캔 성공: {l.last_successful_scan?new Date(l.last_successful_scan).toLocaleString():l.last_successful_scan===null?'확인된 성공 기록이 없습니다':'성공 기록을 확인할 수 없습니다'}</p>
          {admin&&<>
            <AutoScanStatus value={l.auto_scan}/>
            {disconnected&&!active&&<p className="settings-note" role="status">{applied?(progress?.follow_up_scan_id?'교체 폴더가 연결됐습니다. 복구 스캔을 시작합니다.':'교체 폴더가 연결됐습니다. 다시 스캔하면 기존 목록을 복구합니다.'):recoveryScan&&(job.status==='failed'||job.status==='interrupted')?'교체 폴더 복구 스캔이 끝나지 않았습니다. 저장소 연결을 확인한 뒤 스캔을 다시 실행하세요.':`${api?'저장소 진단에서 음악 폴더 연결을 확인하세요. ':''}원래 폴더를 다시 연결한 뒤 스캔하면 기존 목록을 복구합니다.`}</p>}
            {api&&<LibraryDiagnostics key={diagnosticKey} api={api} id={l.id} scanning={active} verifyOriginal={verifyOriginal} actionBusy={busy}/>}
            <button disabled={busy||active} onClick={()=>scan(l.id)}><RefreshCw size={15}/>다시 스캔</button>
            {verifyOriginal&&<details className="storage-scan-report">
              <summary>원본 검증 스캔</summary>
              <p className="settings-note">파일 크기와 수정 시각이 같아도 원본을 읽어 변경 여부를 확인합니다. 파일이 많으면 오래 걸릴 수 있습니다.</p>
              <button type="button" disabled={busy||active} onClick={verifyOriginal}>원본 검증 시작</button>
            </details>}
            {disconnected&&recoverRoot&&!applied&&<div className="storage-scan-report">
              <p className="settings-note">디스크를 교체했다면 기존 경로에 복구한 파일을 검증하세요. 카탈로그에 있던 원본이 모두 일치해야 연결할 수 있습니다.</p>
              <button disabled={busy||active} onClick={()=>recoverRoot(l.id)}>교체 폴더 검증</button>
              {verificationReady&&<button disabled={busy||active} onClick={()=>recoverRoot(l.id,job.id)}>검증한 교체 폴더 연결</button>}
            </div>}
            {job&&<p className="small" role="status">{operationLabel&&`${operationLabel} · `}{scanStatusLabel(job.status)}{recovery&&progress?.total!==undefined&&` · 일치 ${progress.matched??0}/${progress.total} · 불일치 ${progress.mismatched??0}${progress.missing===undefined?'':` · 누락 ${progress.missing}`}`}{recovery==='verify'&&job.status==='complete'&&!verificationReady&&' · 교체 폴더를 연결할 수 없습니다.'}{!recovery&&scanProgressLabel(job.progress)&&` · ${scanProgressLabel(job.progress)}`}{scanError&&!job.failure&&` · ${scanError}`}</p>}
            {job?.failure&&(job.status==='failed'||job.status==='interrupted')&&<ScanFailureNotice code={job.failure.code}/>}
            {api&&job&&retrySubmitted&&<ScanRetryControl key={job.id} api={api} job={job} disabled={busy||active} submitted={retrySubmitted}/>}
            {job?.status==='complete'&&progress?.root_identity_verified&&<p className="small" role="status">원본 일치를 확인하고 저장소 식별 정보를 갱신했습니다.</p>}
            {api&&l.kind!=='navidrome'&&<ArtistNameRules api={api} id={l.id}/>}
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
      {pickLocalFolder ? <div className="storage-disclosure-body">
        <button type="button" className="primary" disabled={busy} onClick={pickLocalFolder}><Folder size={16}/>폴더 선택</button>
      </div> : <form className="storage-disclosure-body" onSubmit={e=>{e.preventDefault();add(draft);}}>
        <label>이름<input value={draft.name} onChange={e=>setDraft({...draft,name:e.target.value})} required/></label>
        <label>서버의 음악 폴더<input value={draft.path} onChange={e=>setDraft({...draft,path:e.target.value})} required/></label>
        <button className="primary" disabled={busy}><Plus size={16}/>등록</button>
      </form>}
    </details>}
  </div>;
}
