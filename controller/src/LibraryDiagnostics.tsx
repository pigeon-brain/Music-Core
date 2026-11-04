import {useEffect,useRef,useState} from 'react';
import type {Api} from './playback/types';
import {rootAdvice} from './libraryStatus';

type Result={root_status:string;checked_at:string;available:number;missing:number;offset:number;limit:number;
  items:{id:string;title:string;path:string;bytes:string}[]};
export default function LibraryDiagnostics({api,id}:{api:Api;id:string}) {
  const [result,setResult]=useState<Result|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('');
  const request=useRef<AbortController|null>(null);
  useEffect(()=>()=>request.current?.abort(),[api,id]);
  async function load(offset=0) {
    request.current?.abort();const controller=new AbortController();request.current=controller;
    setBusy(true);setError('');
    try {const value=await api<Result>(`/libraries/${encodeURIComponent(id)}/diagnostics?offset=${offset}`,'GET',undefined,{signal:controller.signal});if(!controller.signal.aborted)setResult(value);}
    catch(e){if(!controller.signal.aborted)setError((e as {status?:number}).status===501?'서버 업데이트 후 저장소 진단을 사용할 수 있습니다.':e instanceof Error?e.message:'저장소를 확인하지 못했습니다.');}
    finally{if(!controller.signal.aborted)setBusy(false);}
  }
  const advice=result?rootAdvice[result.root_status]:null;
  return <section className="library-diagnostics" aria-label="저장소 진단 및 누락 음원">
    <button disabled={busy} onClick={()=>void load()}>{busy?'확인 중…':result?'상태 다시 확인':'저장소 진단·누락 음원 확인'}</button>
    {error&&<p role="alert">{error}</p>}
    {result&&<>
      <p role="status"><strong>{advice?.title||'저장소 상태 확인 필요'}</strong> · 가용 {result.available.toLocaleString()}곡 · 누락 {result.missing.toLocaleString()}곡</p>
      <p className="small">{advice?.advice}</p>
      <p className="small muted">확인 시각: {new Date(result.checked_at).toLocaleString()} · 누락 목록은 마지막 스캔 기준입니다.</p>
      {result.missing>0&&<>
        <p className="small">누락 표시는 파일 삭제를 뜻하지 않습니다. 기존 곡 정보·좋아요·청취 기록을 유지합니다.</p>
        <ul className="missing-assets">{result.items.map(item=><li key={item.id}><strong>{item.title||'제목 없음'}</strong><code>{item.path}</code></li>)}</ul>
        <div className="row"><button disabled={busy||!result.offset} onClick={()=>void load(Math.max(0,result.offset-result.limit))}>이전</button>
          <span>{result.items.length?result.offset+1:0}–{result.offset+result.items.length} / {result.missing.toLocaleString()}</span>
          <button disabled={busy||result.offset+result.limit>=result.missing} onClick={()=>void load(result.offset+result.limit)}>다음</button></div>
      </>}
    </>}
  </section>;
}
