import {useEffect, useRef, useState} from 'react';
import {Check, RotateCcw, Save, Wifi, Smartphone, Bluetooth, Info, SlidersHorizontal} from 'lucide-react';
import type {Api} from './types';
import type {StreamPreferences} from './streamQuality';
import '../settings.css';
export {default as SignalPath} from './SignalPath';
type Saved={version:number;preferences:StreamPreferences};
const defaults:StreamPreferences={mode:'auto',network_mode:'auto',metered_kbps:192,unmetered_kbps:0,bluetooth_kbps:256,custom_kbps:320};
const rates=[64,96,128,160,192,256,320];
const equal=(a:StreamPreferences,b:StreamPreferences)=>Object.keys(defaults).every(key=>a[key as keyof StreamPreferences]===b[key as keyof StreamPreferences]);
function valid(p:StreamPreferences){return p&&['auto','original','custom'].includes(p.mode)&&['auto','metered','unmetered'].includes(p.network_mode)&&['metered_kbps','unmetered_kbps','bluetooth_kbps'].every(k=>[0,...rates].includes(p[k as keyof StreamPreferences] as number))&&rates.includes(p.custom_kbps);}
export default function StreamSettings({api,profileId,userId='local'}:{api:Api;profileId:string;userId?:string}) {
  const [saved,setSaved]=useState<Saved|null>(null),[draft,setDraft]=useState<StreamPreferences|null>(null);
  const [busy,setBusy]=useState(false),[loading,setLoading]=useState(true),[error,setError]=useState(''),[message,setMessage]=useState(''),[conflict,setConflict]=useState(false),[attempt,setAttempt]=useState(0);
  const key=`music-core.quality-draft:${userId}:${profileId}`,active=useRef(true);
  useEffect(()=>{active.current=true;return()=>{active.current=false;};},[]);
  useEffect(()=>{
    const abort=new AbortController();setLoading(true);setError('');setMessage('');setConflict(false);setSaved(null);setDraft(null);
    void api<Saved>(`/stream-settings/${profileId}`,'GET',undefined,{signal:abort.signal}).then(value=>{
      if(abort.signal.aborted)return;
      let pending:Saved|null=null;try{pending=JSON.parse(sessionStorage.getItem(key)||'null');}catch{}
      setSaved(value);setDraft(pending&&valid(pending.preferences)?pending.preferences:value.preferences);
      if(pending&&valid(pending.preferences)){
        if(pending.version!==value.version){setConflict(true);setError('다른 화면에서 설정이 변경됐습니다. 서버 설정을 다시 불러온 뒤 수정하세요.');}
        else setMessage('저장하지 않은 변경을 복원했습니다.');
      }
    }).catch(e=>{if(!abort.signal.aborted)setError(e.message);}).finally(()=>{if(!abort.signal.aborted)setLoading(false);});
    return()=>abort.abort();
  },[api,profileId,key,attempt]);
  const dirty=!!saved&&!!draft&&!equal(saved.preferences,draft);
  const change=(next:StreamPreferences)=>{
    setDraft(next);setMessage('');
    if(saved)try{if(equal(saved.preferences,next))sessionStorage.removeItem(key);else sessionStorage.setItem(key,JSON.stringify({version:saved.version,preferences:next}));}catch{}
  };
  const set=<K extends keyof StreamPreferences>(field:K,value:StreamPreferences[K])=>{if(draft)change({...draft,[field]:value});};
  const reload=()=>{try{sessionStorage.removeItem(key);}catch{}setAttempt(v=>v+1);};
  const bitrate=(field:'metered_kbps'|'unmetered_kbps'|'bluetooth_kbps'|'custom_kbps',label:string)=>
    <select aria-label={label} value={draft?.[field]} onChange={e=>set(field,Number(e.target.value))}>{(field==='custom_kbps'?rates:[0,...rates]).map(n=><option key={n} value={n}>{n?`${n} kbps`:'제한 없음'}</option>)}</select>;
  return <section className="quality-settings" aria-label="전송 품질 설정">
    <div className="settings-section-title"><h2>전송 품질</h2><span>이 플레이어에 적용</span></div>
    <p className="settings-intro">연결 환경별 전송 상한을 정합니다. 원본이 상한보다 낮으면 그대로 전송합니다.</p>
    {loading&&<p role="status" className="settings-notice">설정을 불러오는 중…</p>}
    {error&&<div role="alert" className="settings-error"><strong>{conflict?'설정 충돌':'설정을 처리하지 못했습니다'}</strong><p>{error}</p><button disabled={busy||loading} onClick={reload}>{saved?'서버 설정 다시 불러오기':'다시 시도'}</button>{saved&&<small>다시 불러오면 저장하지 않은 변경을 버립니다.</small>}</div>}
    {draft&&saved&&<form onSubmit={async e=>{
      e.preventDefault();if(!dirty||busy||conflict)return;setBusy(true);setError('');setMessage('');
      try{const value=await api<Saved>(`/stream-settings/${profileId}`,'PUT',{expected_version:saved.version,preferences:draft});
        try{const pending=JSON.parse(sessionStorage.getItem(key)||'null');if(pending?.version===saved.version&&valid(pending.preferences)&&equal(pending.preferences,draft))sessionStorage.removeItem(key);}catch{}
        if(active.current){setSaved(value);setDraft(value.preferences);setMessage('저장했습니다.');}
      }catch(e){if(active.current){setConflict((e as {status?:number}).status===409);setError((e as {status?:number}).status===409?'다른 화면에서 먼저 저장했습니다. 서버 설정을 불러와 다시 수정하세요.':e instanceof Error?e.message:'저장에 실패했습니다. 변경 사항을 유지합니다.');}}
      finally{if(active.current)setBusy(false);}
    }}>
      <fieldset disabled={busy||conflict} className="quality-fields"><legend className="sr-only">전송 방식과 상한</legend>
        <div className="quality-modes" role="radiogroup" aria-label="전송 방식">{([
          ['auto','자동','연결에 맞춤'],['original','항상 원본','변환 안 함'],['custom','상한 지정','상한 직접 설정']
        ] as const).map(([mode,title,description])=><label key={mode} className={`quality-mode ${draft.mode===mode?'selected':''}`}><input type="radio" name="stream-mode" value={mode} checked={draft.mode===mode} onChange={()=>set('mode',mode)}/><span><strong>{title}</strong><small>{description}</small></span>{draft.mode===mode&&<Check size={17}/>}</label>)}</div>
        {draft.mode==='auto'&&<div className="settings-group"><h3>연결별 상한</h3>
          <div className="setting-row"><Smartphone size={20}/><div><strong>모바일·종량제</strong><p>모바일 데이터와 요금 제한이 있는 연결</p></div>{bitrate('metered_kbps','모바일·종량제 상한')}</div>
          <div className="setting-row"><Wifi size={20}/><div><strong>Wi-Fi·유선·비종량제</strong><p>데이터 사용량에 제한이 없는 연결</p></div>{bitrate('unmetered_kbps','Wi-Fi·유선·비종량제 상한')}</div>
          <div className="setting-row"><Bluetooth size={20}/><div><strong>Bluetooth</strong><p>Bluetooth 출력이 확인됐을 때 적용</p></div>{bitrate('bluetooth_kbps','Bluetooth 연결 시 전송 상한')}</div>
          <div className="setting-row network-override"><Info size={20}/><div><strong>네트워크 판정</strong><p>{window.MusicCoreDesktop?.platform==='win32'?'Windows의 종량제 설정을 자동으로 읽습니다.':'연결 정보를 자동으로 읽고, 필요하면 직접 지정합니다.'}</p></div><select aria-label="네트워크 판정" value={draft.network_mode} onChange={e=>set('network_mode',e.target.value as StreamPreferences['network_mode'])}><option value="auto">자동 감지</option><option value="metered">항상 종량제</option><option value="unmetered">항상 비종량제</option></select></div>
          <p className="settings-note">자동 판정이 불가능하면 종량제 상한을 사용합니다. Bluetooth 256 kbps는 데이터 절약 기본값이며 이어폰의 측정 한도가 아닙니다.</p>
        </div>}
        {draft.mode==='custom'&&<div className="settings-group"><div className="setting-row"><SlidersHorizontal size={20}/><div><strong>전송 상한</strong><p>모든 연결에서 이 상한을 사용</p></div>{bitrate('custom_kbps','전송 상한')}</div></div>}
        {draft.mode==='original'&&<div className="settings-notice"><Info size={20}/><p>네트워크·기기 제한과 관계없이 원본 파일을 전송합니다. 파일 크기에 따라 데이터 사용량이 늘어납니다.</p></div>}
      </fieldset>
      <details className="settings-help"><summary>변환 방식과 적용 시점</summary><p>상한을 넘으면 MP3로 변환합니다. 자동 모드에서 샘플레이트 제한만 필요하면 FLAC으로 변환합니다. 저장 후 실제 전송 형식이 바뀌는 경우 현재 곡부터 다시 연결됩니다. 오프라인 보관은 원본을 유지합니다.</p></details>
      <div className="settings-savebar"><span role="status">{busy?'저장 중…':dirty?'저장하지 않은 변경':message||'저장된 설정'}</span><div>
        <button type="button" disabled={busy||conflict} onClick={()=>change({...defaults})}><RotateCcw size={15}/>기본값</button>
        <button type="button" disabled={!dirty||busy||conflict} onClick={()=>{change({...saved.preferences});setError('');}}>변경 취소</button>
        <button className="primary" type="submit" disabled={!dirty||busy||conflict}><Save size={16}/>{busy?'저장 중…':'저장'}</button>
      </div></div>
    </form>}
  </section>;
}
