import {useState} from 'react';
import {ChevronDown,MonitorSpeaker,RefreshCw,Server} from 'lucide-react';
import Connections from './Connections';
import RemoteSources from './RemoteSources';
import {playerConnection} from './connectionBridge';
import {stateLabel} from './playback/types';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';

export default function MediaSourceManagement({api,client,online,admin}:{api:Api;client:PlaybackClient;online:boolean;admin:boolean}){
  const [open,setOpen]=useState(false),[sourcesOpen,setSourcesOpen]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState('');
  const state=client.state;
  const shared=!['subsonic','files'].includes(playerConnection?.kind||'core');
  const disabled=busy||client.busy||!online;
  async function run(work:()=>Promise<unknown>){if(busy)return;setBusy(true);setError('');try{await work();}catch(e){setError(e instanceof Error?e.message:'연결을 확인하세요.');}finally{setBusy(false);}}
  return <section className="settings-card media-source-management">
    <button className="settings-link" aria-expanded={open} aria-controls="media-source-controls" onClick={()=>setOpen(v=>!v)}><Server size={21}/><span><strong>미디어 소스 관리</strong><small>서버 연결·재생 세션·출력 플레이어</small></span><ChevronDown size={18}/></button>
    {open&&<div id="media-source-controls">
      <Connections/>
      {online&&shared&&admin&&<details className="storage-disclosure" onToggle={e=>setSourcesOpen(e.currentTarget.open)}><summary>Core 서버의 음악 소스</summary>{sourcesOpen&&<div className="storage-disclosure-body"><RemoteSources api={api}/></div>}</details>}
      <h3><MonitorSpeaker size={18}/>서버와 플레이어</h3>
      {!online||!client.connected?<p role="status">음악 소스에 연결한 뒤 재생 상태를 확인할 수 있습니다.</p>:state?<>
        <p className="settings-intro">{shared?'선택한 Core 세션의 출력 플레이어를 제어합니다.':'현재 소스는 이 기기의 플레이어에서 직접 재생합니다.'}</p>
        {shared&&<label>재생 세션<select aria-label="관리할 재생 세션" value={state.id} disabled={disabled} onChange={e=>void run(()=>client.switchSession(e.target.value))}>
          {client.sessions.some(s=>s.id===state.id)?null:<option value={state.id}>{state.name}</option>}
          {client.sessions.map(s=><option key={s.id} value={s.id}>{s.name}</option>)}
        </select></label>}
        <dl className="media-source-status"><div><dt>음악 소스</dt><dd>{playerConnection?.name||'현재 Music Core 서버'}</dd></div><div><dt>출력 플레이어</dt><dd>{state.output.connected?(state.output.label||'연결된 플레이어'):'연결 안 됨'}{state.output.connected&&state.output.id===client.clientId?' · 이 기기':''}</dd></div><div><dt>재생 상태</dt><dd>{stateLabel[state.observed_state]}</dd></div></dl>
        <div className="row"><button disabled={disabled||!state.queue_count} onClick={()=>void run(client.claimHere)}>{state.output.connected&&state.output.id!==client.clientId?'이 기기로 출력 전환':'여기서 재생'}</button><button disabled={disabled||!state.output.connected} onClick={()=>void run(()=>client.act(state.desired_state==='playing'?'pause':'play'))}>{state.desired_state==='playing'?'일시정지':'재생'}</button><button disabled={disabled||!state.output.connected} onClick={()=>void run(()=>client.act('release_output'))}>출력 연결 해제</button><button disabled={disabled} onClick={()=>void run(client.refresh)}><RefreshCw size={16}/>상태 새로고침</button></div>
        {shared&&<p className="settings-note">세션을 바꾸면 이 기기의 기존 출력 연결이 해제됩니다. 출력 전환은 다른 플레이어의 재생을 이 기기로 가져옵니다.</p>}
      </>:<p role="status">재생 세션을 불러오는 중…</p>}
      {error&&<p className="error" role="alert">{error}</p>}
    </div>}
  </section>;
}
