import {useEffect,useState} from 'react';
import {readReplayGain,replayGainPreferences,replayGainForOutput,replayGainKey,replayGainEvent,maxReplayGainOutputs,
  type ReplayGainMode,type ReplayGainSettings,type ReplayGainPreferences,type ReplayGainOutput} from './playback/replayGain';
import {subscribeGainOutput} from './playback/replayGainOutput';
import {connectionRequest,isDirectConnection,packagedHost} from './connectionBridge';
import {NativeEndpoint} from './playback/NativeEndpoint';
import {Headphones,SlidersHorizontal,SkipBack,Shuffle,Sun,RotateCcw,Volume2} from 'lucide-react';
import {mixSizes,playbackDefaults,usePlaybackPreferences} from './playback/preferences';
import {useScreenAwakeStatus} from './playback/useScreenAwake';
import {readAutoVolume,writeAutoVolume} from './playback/autoVolume';

export default function PlaybackSettings(){
  const preferences=usePlaybackPreferences(),status=useScreenAwakeStatus(),[error,setError]=useState(''),[reset,setReset]=useState(false);
  const native=NativeEndpoint.present();
  const [autoVolume,setAutoVolume]=useState<boolean|null>(()=>native?null:readAutoVolume());
  const [savingAutoVolume,setSavingAutoVolume]=useState(false);
  useEffect(()=>{
    if(!native)return;
    const abort=new AbortController();
    void connectionRequest<{enabled:boolean}>('auto-volume-settings',undefined,abort.signal)
      .then(value=>{if(!abort.signal.aborted&&typeof value.enabled==='boolean')setAutoVolume(value.enabled);})
      .catch(()=>{if(!abort.signal.aborted)setAutoVolume(null);});
    return ()=>abort.abort();
  },[native]);
  async function changeAutoVolume(enabled:boolean){
    setSavingAutoVolume(true);
    try{
      if(native)await connectionRequest('auto-volume',{enabled});
      else writeAutoVolume(enabled);
      setAutoVolume(enabled);
      setError('');
    }catch{setError('곡 간 음량 맞추기 설정을 저장하지 못했습니다.');}
    finally{setSavingAutoVolume(false);}
  }
  const [gain,setGain]=useState<ReplayGainPreferences|null>(()=>native?null:readReplayGain());
  const [output,setOutput]=useState<ReplayGainOutput|null>(null),[target,setTarget]=useState('');
  const [savingGain,setSavingGain]=useState(false);
  useEffect(()=>subscribeGainOutput(setOutput),[]);
  useEffect(()=>{
    if(native){
      const abort=new AbortController();
      void connectionRequest('replay-gain-settings',undefined,abort.signal)
        .then(value=>setGain(replayGainPreferences(value)))
        .catch(()=>{if(!abort.signal.aborted)setError('음량 보정 설정을 불러오지 못했습니다.');});
      return ()=>abort.abort();
    }
    const changed=()=>setGain(readReplayGain());
    window.addEventListener(replayGainEvent,changed);
    return ()=>window.removeEventListener(replayGainEvent,changed);
  },[native]);
  const savedOutputs=Object.entries(gain?.outputs??{});
  const choices=[...(output?[output]:[]),...savedOutputs.filter(([id])=>id!==output?.id).map(([id,profile])=>({id,name:profile.name}))];
  const selected=choices.find(item=>item.id===target);
  const currentGain=gain&&replayGainForOutput(gain,selected?.id??null);
  const override=selected&&gain?.outputs[selected.id];
  const outputLimit=!!(selected&&!override&&savedOutputs.length>=maxReplayGainOutputs);
  async function saveGain(next:ReplayGainPreferences){
    setSavingGain(true);
    try{
      const checked=replayGainPreferences(next);
      if(native)await connectionRequest('replay-gain',checked);
      else {
        localStorage.setItem(replayGainKey,JSON.stringify(checked));
        window.dispatchEvent(new Event(replayGainEvent));
      }
      setGain(checked);setError('');
    }catch{setError('음량 보정 설정을 저장하지 못했습니다.');}
    finally{setSavingGain(false);}
  }
  function changeGain(patch:Partial<ReplayGainSettings>){
    if(!gain||!currentGain||outputLimit)return;
    if(!selected){void saveGain({...gain,...patch});return;}
    const {mode,preamp}=currentGain;
    void saveGain({...gain,outputs:{...gain.outputs,[selected.id]:{mode,preamp,...patch,name:selected.name}}});
  }
  function clearGain(){
    if(!gain||!selected)return;
    const outputs={...gain.outputs};
    delete outputs[selected.id];
    void saveGain({...gain,outputs});
  }
  function change(patch:Parameters<typeof preferences.change>[0]){try{preferences.change(patch);setError('');}catch{setError('재생 설정을 저장하지 못했습니다. 저장 공간과 브라우저 권한을 확인하세요.');}}
  return <section className="settings-card"><div className="settings-section-title"><h2>재생</h2><span>이 앱·브라우저에 적용</span></div>
    <div className="setting-row"><SkipBack size={20}/><div><strong>이전 버튼으로 현재 곡 다시 시작</strong><p>{preferences.restartPreviousSeconds}초 이상 진행됐으면 처음으로 이동합니다. 처음으로 이동한 직후 다시 누르면 이전 곡으로 이동합니다.</p></div><input type="checkbox" aria-label="이전 버튼으로 현재 곡 다시 시작" checked={preferences.restartPrevious} onChange={e=>change({restartPrevious:e.target.checked})}/></div>
    <div className="setting-row"><SkipBack size={20}/><div><strong>다시 시작 기준 시간</strong></div><select aria-label="다시 시작 기준 시간" disabled={!preferences.restartPrevious} value={preferences.restartPreviousSeconds} onChange={e=>change({restartPreviousSeconds:Number(e.target.value)})}>{Array.from({length:30},(_,i)=><option key={i+1} value={i+1}>{i+1}초</option>)}</select></div>
    <div className="setting-row"><Shuffle size={20}/><div><strong>믹스 곡 수</strong><p>홈의 트랙·연대·좋아요·높은 별점 믹스에 적용합니다.</p></div><select aria-label="믹스 곡 수" value={preferences.mixCount} onChange={e=>change({mixCount:Number(e.target.value)})}>{mixSizes.map(n=><option key={n} value={n}>{n}곡</option>)}</select></div>
    <div className="setting-row"><Sun size={20}/><div><strong>재생 중 화면 켜 두기</strong><p>이 화면에서 음악이 재생될 때 적용합니다. 일시정지하거나 앱을 가리면 해제됩니다.</p>{preferences.keepScreenAwake&&<small role="status">{{off:'재생 대기',waiting:'화면 유지 요청 중',active:'화면 유지 중',unavailable:'기기·브라우저의 절전 정책으로 화면을 유지할 수 없습니다.'}[status]}</small>}</div><input type="checkbox" aria-label="재생 중 화면 켜 두기" checked={preferences.keepScreenAwake} onChange={e=>change({keepScreenAwake:e.target.checked})}/></div>
    <p className="settings-note">일시정지 상태에서 이전·다음 곡으로 이동해도 일시정지를 유지합니다.</p>
    <div className="setting-row">
      <Volume2 size={20} aria-hidden="true"/>
      <div><strong>곡 간 음량 맞추기</strong><p>큰 곡만 처음부터 끝까지 같은 비율로 낮춥니다. 서버에 연결된 상태에서 다음 곡부터 적용하며, 처음 듣는 곡은 음량을 확인하는 동안 대기할 수 있습니다.</p>
        {(autoVolume===null||isDirectConnection())&&<small>Music Core 서버에 연결한 라이브러리에서 사용할 수 있습니다.</small>}
      </div>
      <input type="checkbox" aria-label="곡 간 음량 맞추기" checked={autoVolume===true&&!isDirectConnection()}
        disabled={autoVolume===null||isDirectConnection()||savingAutoVolume||(!native&&typeof AudioContext==='undefined')}
        onChange={e=>void changeAutoVolume(e.target.checked)}/>
    </div>
    {packagedHost()&&<div className="setting-row"><Headphones size={20} aria-hidden="true"/><div><strong>음량 보정 출력</strong>
      <p>{output? `확인된 출력 · ${output.name}`:'재생을 시작하면 확인된 출력 장치를 선택할 수 있습니다.'}</p>
      {selected&&<small>{override?'이 장치의 설정 사용 중':outputLimit?'저장 한도에 도달했습니다. 이전 장치 설정을 지워 주세요.':'기본 설정 사용 중'}</small>}
      </div><select aria-label="음량 보정 출력" disabled={!gain||savingGain} value={selected?.id??''} onChange={e=>setTarget(e.target.value)}>
      <option value="">기본 설정</option>
      {choices.map(item=><option key={item.id} value={item.id}>{item.name}{choices.some(other=>other.id!==item.id&&other.name===item.name)?` (${item.id.slice(-4)})`:''}{output?.id===item.id?' · 현재':''}</option>)}
      </select></div>}
    <div className="setting-row">
      <Volume2 size={20} aria-hidden="true"/>
      <div><strong>곡 간 음량 보정 (ReplayGain)</strong><p>곡마다 음량이 크게 달라지면 ‘곡 기준’을 선택하세요. ‘자동’은 셔플을 끈 앨범 재생에 앨범 기준을 적용합니다. 보정 태그가 없는 곡은 원래 음량으로 재생합니다.</p></div>
      <select aria-label="음량 보정" disabled={!currentGain||savingGain||outputLimit} value={currentGain?.mode??'off'} onChange={e=>changeGain({mode:e.target.value as ReplayGainMode})}>
        <option value="off">끄기</option><option value="auto">자동</option><option value="track">곡 기준</option><option value="album">앨범 기준</option>
      </select>
    </div>
    <div className="setting-row"><SlidersHorizontal size={20} aria-hidden="true"/><div><strong>음량 보정 추가 조정</strong><p>피크 태그가 없으면 원본보다 증폭하지 않습니다.</p></div><select aria-label="음량 보정 추가 조정" disabled={!currentGain||savingGain||outputLimit||currentGain.mode==='off'} value={currentGain?.preamp??0} onChange={e=>changeGain({preamp:Number(e.target.value)})}>{Array.from({length:25},(_,i)=><option key={i-12} value={i-12}>{i-12} dB</option>)}</select></div>
    {override&&<button disabled={savingGain} onClick={clearGain}>선택한 출력을 기본 설정으로 되돌리기</button>}
    <button onClick={()=>setReset(true)}><RotateCcw size={16}/>재생 설정 초기화</button>
    {reset&&<div className="settings-restore-preview"><p>이전 버튼 다시 시작 켜기 · 기준 3초 · 믹스 30곡 · 화면 유지 끄기로 초기화합니다.</p><div className="row"><button onClick={()=>{change(playbackDefaults);setReset(false);}}>초기화 적용</button><button onClick={()=>setReset(false)}>취소</button></div></div>}
    {error&&<p role="alert" className="error">{error}</p>}
  </section>;
}
