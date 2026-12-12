import {useEffect,useRef,useState} from 'react';
import type {Api} from './playback/types';
import {rootAdvice,scanStatusLabel} from './libraryStatus';
import './libraryDiagnostics.css';

type Result={root_status:string;catalog_status?:string;root_verification_required?:boolean;checked_at:string;available:number;missing:number;offset:number;limit:number;
  missing_impact?:{basis:'last_scan';status:'ready'|'unavailable';reason?:string;favorite_recordings:number;favorite_recordings_with_available_copy:number;playlist_entries:number;playlists:number};
  items:{id:string;title:string;path:string;bytes:string}[]};
type Props={api:Api;id:string;scanning:boolean;verifyOriginal?:()=>void;actionBusy:boolean};
export default function LibraryDiagnostics({api,id,scanning,verifyOriginal,actionBusy}:Props) {
  const [result,setResult]=useState<Result|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('');
  const request=useRef<AbortController|null>(null);
  useEffect(()=>{
    setResult(null);setBusy(false);setError('');
    return ()=>request.current?.abort();
  },[api,id]);
  async function load(offset=0) {
    request.current?.abort();const controller=new AbortController();request.current=controller;
    setBusy(true);setError('');
    try {const value=await api<Result>(`/libraries/${encodeURIComponent(id)}/diagnostics?offset=${offset}`,'GET',undefined,{signal:controller.signal});if(!controller.signal.aborted)setResult(value);}
    catch(e){if(!controller.signal.aborted)setError((e as {status?:number}).status===501?'서버 업데이트 후 저장소 진단을 사용할 수 있습니다.':e instanceof Error?e.message:'저장소를 확인하지 못했습니다.');}
    finally{if(!controller.signal.aborted)setBusy(false);}
  }
  const advice=result?rootAdvice[result.root_status]:null;
  const reconnected=result?.root_status==='accessible'&&result.catalog_status==='unavailable';
  const needsVerification=result?.root_status==='accessible'&&result.root_verification_required===true;
  const title=needsVerification?'기존 저장소 식별 정보 확인 필요':reconnected?'음악 폴더에 다시 접근할 수 있습니다':advice?.title||'저장소 상태 확인 필요';
  const guidance=needsVerification
    ?'원래 음악 폴더가 연결돼 있을 때 원본 검증을 실행하세요. 기존 원본 해시가 모두 일치하면 저장소 식별 정보를 갱신합니다.'
    :reconnected
    ? scanning?'진행 중인 스캔에서 곡 상태를 다시 확인합니다.':'다시 스캔을 누르면 복구된 곡을 기존 음악 목록에 반영합니다.'
    : advice?.advice;
  return <section className="library-diagnostics" aria-label="저장소 진단 및 누락 음원" aria-busy={busy}>
    <button disabled={busy} onClick={()=>void load()}>{busy?'확인 중…':result?'상태 다시 확인':'저장소 진단·누락 음원 확인'}</button>
    {error&&<p role="alert">{error}</p>}
    {result&&<>
      <p role="status"><strong>연결 확인 · {title}</strong></p>
      {guidance&&<p className="small">{guidance}</p>}
      {needsVerification&&!error&&verifyOriginal&&<button type="button" disabled={busy||scanning||actionBusy} onClick={verifyOriginal}>원본 검증으로 식별 정보 갱신</button>}
      <p className="small muted">확인 시각 <time dateTime={result.checked_at}>{new Date(result.checked_at).toLocaleString()}</time></p>
      <p className="library-diagnostics-catalog small"><strong>스캔 기록</strong>
        {result.catalog_status&&<span>{scanStatusLabel(result.catalog_status)}</span>}
        <span>가용으로 기록 {result.available.toLocaleString()}곡</span>
        <span>누락으로 기록 {result.missing.toLocaleString()}곡</span>
      </p>
      {result.missing>0&&<>
        <p className="small">누락 표시는 파일 삭제를 뜻하지 않습니다. 기존 곡 정보·좋아요·청취 기록을 유지합니다.</p>
        {result.missing_impact&&<section className="missing-impact" aria-label="누락 음원의 연결 정보">
          <header><h4>정리 전에 확인할 연결 정보</h4><span>마지막 스캔 기준</span></header>
          {result.missing_impact.status==='ready'?<>
            <dl>
              <div><dt>좋아요한 곡</dt><dd>{result.missing_impact.favorite_recordings.toLocaleString()}<small>곡</small></dd></div>
              <div><dt>연결된 재생목록</dt><dd>{result.missing_impact.playlists.toLocaleString()}<small>개</small></dd></div>
              <div><dt>재생목록 안의 항목</dt><dd>{result.missing_impact.playlist_entries.toLocaleString()}<small>개</small></dd></div>
            </dl>
            <p>좋아요는 같은 녹음을 한 곡으로 셉니다. 이 중 <strong>{result.missing_impact.favorite_recordings_with_available_copy.toLocaleString()}곡</strong>은 다른 파일이 가용으로 기록돼 있습니다.</p>
            <p className="small muted">내 계정의 연결 정보입니다. 재생목록에서 같은 파일을 여러 번 넣은 항목은 각각 셉니다. 이 확인으로 곡이나 연결 정보가 삭제되지는 않습니다.</p>
          </>:<p role="status">{result.missing_impact.reason==='scan_active'?'스캔이 진행 중입니다. 완료 후 연결 정보를 다시 확인하세요.':result.missing_impact.reason==='scan_incomplete'?'완료된 스캔 기록이 필요합니다. 저장소를 확인하고 다시 스캔하세요.':'저장소 연결과 식별 정보를 확인한 뒤 연결 정보를 다시 확인하세요.'}</p>}
        </section>}
        <ul className="missing-assets">{result.items.map(item=><li key={item.id}><strong>{item.title||'제목 없음'}</strong><code>{item.path}</code></li>)}</ul>
        <div className="row"><button disabled={busy||!result.offset} onClick={()=>void load(Math.max(0,result.offset-result.limit))}>이전</button>
          <span>{result.items.length?result.offset+1:0}–{result.offset+result.items.length} / {result.missing.toLocaleString()}</span>
          <button disabled={busy||result.offset+result.limit>=result.missing} onClick={()=>void load(result.offset+result.limit)}>다음</button></div>
      </>}
    </>}
  </section>;
}
