import {useEffect,useState} from 'react';
import {Activity,ChevronDown} from 'lucide-react';
import type {Api} from './playback/types';
import './analysisStatus.css';
type Evidence={asset_id:string;state:'current_revision'|'previous_revision'|'analysis_data_present'|'unconfirmed'|'unavailable';revision_verified:boolean;reason?:string};
type Result={provider:'audiomuse';scope:'tracks';checked_at:string;tracks:Evidence[]};
export function trackAnalysisEvidence(value:unknown,assetId:string):Evidence|null{
 const result=value as Result;if(!result||result.provider!=='audiomuse'||result.scope!=='tracks'||!Array.isArray(result.tracks)||result.tracks.length!==1)return null;
 const track=result.tracks[0];return track&&track.asset_id===assetId&&['current_revision','previous_revision','analysis_data_present','unconfirmed','unavailable'].includes(track.state)&&track.revision_verified===(track.state==='current_revision')?track:null;
}
export function TrackAnalysisSummary({value}:{value:Evidence}){
 if(value.state==='current_revision')return <><strong role="status">현재 원본 분석 확인됨</strong><p>AudioMuse가 분석한 파일이 현재 등록된 원본과 일치합니다.</p></>;
 if(value.state==='previous_revision')return <><strong role="status">이전 원본 분석 데이터</strong><p>현재 등록된 원본이 바뀌었습니다. AudioMuse에서 이 곡을 다시 분석해야 합니다.</p></>;
 return <><strong role="status">{value.state==='analysis_data_present'?'분석 데이터 확인됨':value.state==='unconfirmed'?'분석 데이터 미확인':'분석 데이터 조회 불가'}</strong>
  {value.state==='analysis_data_present'?<p>이 곡 ID에 연결된 분석 데이터가 있습니다. 현재 원본 파일과 일치하는 분석인지, 추천 목록에 반영됐는지는 아직 확인되지 않았습니다.</p>:value.state==='unconfirmed'?<p>{value.reason==='file_changed'?'조회 중 곡 정보가 변경됐습니다. 다시 확인해 주세요.':'이 곡의 분석 데이터를 확인하지 못했습니다. 분석 실패나 대기 상태로 단정할 수 없습니다.'}</p>:<p>{value.reason==='not_configured'?'AudioMuse 연결이 설정되지 않았습니다.':'분석 엔진의 응답을 확인하지 못했습니다. 잠시 후 다시 확인해 주세요.'}</p>}
  <p className="analysis-scope">분석 상태 조회는 재생과 큐를 변경하지 않습니다.</p></>;
}
export default function TrackAnalysis({api,assetId}:{api:Api;assetId:string}){
 const [open,setOpen]=useState(false),[revision,setRevision]=useState(0),[value,setValue]=useState<Evidence|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState('');
 useEffect(()=>{if(!open)return;const abort=new AbortController();setBusy(true);setValue(null);setError('');
  void api<unknown>('/discovery/track-analysis','POST',{asset_ids:[assetId]},{signal:abort.signal}).then(result=>{if(abort.signal.aborted)return;const found=trackAnalysisEvidence(result,assetId);if(!found)throw Error('invalid');setValue(found);})
   .catch(()=>{if(!abort.signal.aborted)setError('이 곡의 분석 데이터를 조회하지 못했습니다. 연결과 접근 권한을 확인해 주세요.');}).finally(()=>{if(!abort.signal.aborted)setBusy(false);});
  return()=>abort.abort();
 },[api,assetId,open,revision]);
 return <details className="analysis-status" onToggle={event=>setOpen(event.currentTarget.open)}><summary><Activity size={18}/><strong>이 곡의 분석 상태</strong><ChevronDown size={16}/></summary>{open&&<div className="analysis-status-body" aria-busy={busy}>
  {busy&&<p role="status">분석 데이터 확인 중…</p>}{error&&<p role="alert">{error}</p>}{value&&<TrackAnalysisSummary value={value}/>}
  <button disabled={busy} onClick={()=>setRevision(v=>v+1)}>분석 데이터 다시 확인</button>
 </div>}</details>;
}
