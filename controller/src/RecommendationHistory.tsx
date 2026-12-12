import {useEffect,useState} from 'react';
import {History,ChevronDown} from 'lucide-react';
import type {Api} from './playback/types';
import {display,type Track} from './types';
import RecommendationEvidence from './RecommendationEvidence';
import './analysisStatus.css';
import './recommendationHistory.css';
type Entry={entry_id:string;asset_id:string;method:string;added_at:string};
export function readRecommendationHistory(value:unknown):Entry[]{
 const data=value as {entries?:unknown;history_limit?:unknown};
 if(!data||data.history_limit!==100||!Array.isArray(data.entries)||data.entries.length>100)throw Error('invalid history');
 const seen=new Set<string>();
 return data.entries.map(value=>{const e=value as Entry;
  if(!e||typeof e.entry_id!=='string'||!e.entry_id||seen.has(e.entry_id)||typeof e.asset_id!=='string'||!e.asset_id||typeof e.method!=='string'||typeof e.added_at!=='string'||!Number.isFinite(Date.parse(e.added_at)))throw Error('invalid history');
  seen.add(e.entry_id);return {entry_id:e.entry_id,asset_id:e.asset_id,method:e.method,added_at:e.added_at};
 });
}
export default function RecommendationHistory({api,sessionId}:{api:Api;sessionId:string}){
 const [open,setOpen]=useState(false),[revision,setRevision]=useState(0),[rows,setRows]=useState<{entry:Entry;track?:Track}[]|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('');
 useEffect(()=>{if(!open)return;const abort=new AbortController();setRows(null);setError('');setBusy(true);
  void (async()=>{const entries=readRecommendationHistory(await api<unknown>(`/playback/sessions/${encodeURIComponent(sessionId)}/autodj/history`,'GET',undefined,{signal:abort.signal}));
   if(abort.signal.aborted)return;
   const ids=[...new Set(entries.map(e=>e.asset_id))];
   const catalog=ids.length?await api<{items:Track[]}>('/catalog/query','POST',{asset_ids:ids,limit:100,include_unavailable:false},{signal:abort.signal}):{items:[]};
   if(abort.signal.aborted)return;
   const tracks=new Map(catalog.items.filter(t=>ids.includes(t.id)).map(t=>[t.id,t]));
   setRows(entries.map(entry=>({entry,track:tracks.get(entry.asset_id)})));
  })().catch(()=>{if(!abort.signal.aborted)setError('추천 추가 내역을 불러오지 못했습니다. 연결과 접근 권한을 확인해 주세요.');}).finally(()=>{if(!abort.signal.aborted)setBusy(false);});
  return()=>abort.abort();
 },[api,sessionId,open,revision]);
 return <details className="analysis-status recommendation-history" onToggle={event=>setOpen(event.currentTarget.open)}><summary><History size={18}/><strong>추천으로 추가된 곡</strong><ChevronDown size={16}/></summary>{open&&<div className="analysis-status-body" aria-busy={busy}>
  <p className="analysis-scope">현재 재생 세션에서 자동으로 추가한 최근 100곡입니다. 직접 추가한 곡과 청취 기록은 포함하지 않습니다.</p>
  {busy&&<p role="status">추가 내역 확인 중…</p>}{error&&<p role="alert">{error}</p>}
  {rows?.length===0&&<p role="status">기록된 추천 추가 내역이 없습니다.</p>}
  {!!rows?.length&&<ol aria-label="추천 추가 내역">{rows.map(({entry,track})=><li key={entry.entry_id}>
   <strong>{track?display(track.metadata.title):'곡 정보 확인 불가'}</strong>{track&&<span>{display(track.metadata.artist)}</span>}
   <RecommendationEvidence method={entry.method} similarity={null} reason=""/>
   <time dateTime={entry.added_at}>{new Date(entry.added_at).toLocaleString()}</time>
  </li>)}</ol>}
  <button disabled={busy} onClick={()=>setRevision(v=>v+1)}>추천 내역 새로고침</button>
 </div>}</details>;
}
