import {useEffect,useState} from 'react';
import {readReplayGain,validateReplayGain,replayGainKey,replayGainEvent,type ReplayGainMode} from './playback/replayGain';
import {connectionRequest} from './connectionBridge';
import {NativeEndpoint} from './playback/NativeEndpoint';
import {SkipBack,Shuffle,Sun,RotateCcw} from 'lucide-react';
import {mixSizes,playbackDefaults,usePlaybackPreferences} from './playback/preferences';
import {useScreenAwakeStatus} from './playback/useScreenAwake';

export default function PlaybackSettings(){
  const preferences=usePlaybackPreferences(),status=useScreenAwakeStatus(),[error,setError]=useState(''),[reset,setReset]=useState(false);
  const [gain,setGain]=useState(readReplayGain);
  useEffect(()=>{const changed=()=>setGain(readReplayGain());window.addEventListener(replayGainEvent,changed);return()=>window.removeEventListener(replayGainEvent,changed);},[]);
  async function changeGain(patch:Partial<typeof gain>){try{const next=validateReplayGain({...gain,...patch});if(NativeEndpoint.present())await connectionRequest('replay-gain',next);localStorage.setItem(replayGainKey,JSON.stringify(next));window.dispatchEvent(new Event(replayGainEvent));setError('');}catch{setError('음량 보정 설정을 저장하지 못했습니다.');}}
  function change(patch:Parameters<typeof preferences.change>[0]){try{preferences.change(patch);setError('');}catch{setError('재생 설정을 저장하지 못했습니다. 저장 공간과 브라우저 권한을 확인하세요.');}}
  return <section className="settings-card"><div className="settings-section-title"><h2>재생</h2><span>이 앱·브라우저에 적용</span></div>
    <div className="setting-row"><SkipBack size={20}/><div><strong>이전 버튼으로 현재 곡 다시 시작</strong><p>{preferences.restartPreviousSeconds}초 이상 진행됐으면 처음으로 이동합니다. 처음으로 이동한 직후 다시 누르면 이전 곡으로 이동합니다.</p></div><input type="checkbox" aria-label="이전 버튼으로 현재 곡 다시 시작" checked={preferences.restartPrevious} onChange={e=>change({restartPrevious:e.target.checked})}/></div>
    <div className="setting-row"><SkipBack size={20}/><div><strong>다시 시작 기준 시간</strong></div><select aria-label="다시 시작 기준 시간" disabled={!preferences.restartPrevious} value={preferences.restartPreviousSeconds} onChange={e=>change({restartPreviousSeconds:Number(e.target.value)})}>{Array.from({length:30},(_,i)=><option key={i+1} value={i+1}>{i+1}초</option>)}</select></div>
    <div className="setting-row"><Shuffle size={20}/><div><strong>믹스 곡 수</strong><p>홈의 트랙·연대·좋아요·높은 별점 믹스에 적용합니다.</p></div><select aria-label="믹스 곡 수" value={preferences.mixCount} onChange={e=>change({mixCount:Number(e.target.value)})}>{mixSizes.map(n=><option key={n} value={n}>{n}곡</option>)}</select></div>
    <div className="setting-row"><Sun size={20}/><div><strong>재생 중 화면 켜 두기</strong><p>이 화면에서 음악이 재생될 때 적용합니다. 일시정지하거나 앱을 가리면 해제됩니다.</p>{preferences.keepScreenAwake&&<small role="status">{{off:'재생 대기',waiting:'화면 유지 요청 중',active:'화면 유지 중',unavailable:'기기·브라우저의 절전 정책으로 화면을 유지할 수 없습니다.'}[status]}</small>}</div><input type="checkbox" aria-label="재생 중 화면 켜 두기" checked={preferences.keepScreenAwake} onChange={e=>change({keepScreenAwake:e.target.checked})}/></div>
    <p className="settings-note">일시정지 상태에서 이전·다음 곡으로 이동해도 일시정지를 유지합니다.</p>
    <div className="setting-row"><div><strong>음량 보정 (ReplayGain)</strong><p>파일의 측정 태그로 곡 간 음량 차이를 줄입니다. 태그가 없으면 원래 음량으로 재생합니다.</p></div><select aria-label="음량 보정" value={gain.mode} onChange={e=>void changeGain({mode:e.target.value as ReplayGainMode})}><option value="off">끄기</option><option value="track">곡 기준</option><option value="album">앨범 기준</option></select></div>
    <div className="setting-row"><div><strong>음량 보정 추가 조정</strong><p>피크 태그가 없으면 원본보다 증폭하지 않습니다.</p></div><select aria-label="음량 보정 추가 조정" disabled={gain.mode==='off'} value={gain.preamp} onChange={e=>void changeGain({preamp:Number(e.target.value)})}>{Array.from({length:25},(_,i)=><option key={i-12} value={i-12}>{i-12} dB</option>)}</select></div>
    <button onClick={()=>setReset(true)}><RotateCcw size={16}/>재생 설정 초기화</button>
    {reset&&<div className="settings-restore-preview"><p>이전 버튼 다시 시작 켜기 · 기준 3초 · 믹스 30곡 · 화면 유지 끄기로 초기화합니다.</p><div className="row"><button onClick={()=>{change(playbackDefaults);setReset(false);}}>초기화 적용</button><button onClick={()=>setReset(false)}>취소</button></div></div>}
    {error&&<p role="alert" className="error">{error}</p>}
  </section>;
}
