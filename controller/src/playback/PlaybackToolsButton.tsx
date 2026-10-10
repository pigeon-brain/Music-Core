import {useCallback,useEffect,useRef,useState} from 'react';
import {Moon,SlidersHorizontal,X,Share2,FileUp,Info,Search,ChevronRight,ArrowLeft,Gauge} from 'lucide-react';
import {shareTrack,shareFile,webSearch} from './trackSharing';
import {display,duration} from '../types';
import type {Api} from './types';
import type {PlaybackToolsPatch} from './BrowserPlaybackTools';
import type {PlaybackClient} from './usePlayback';
import {useBackAction} from '../useBackAction';
import './playbackTools.css';
export default function PlaybackToolsButton({client,api,openAction=0,layoutAction}:{client:PlaybackClient;api?:Api;openAction?:number;layoutAction?:()=>void}){
 const [view,setView]=useState<'list'|'speed'|'timer'|'eq'|'details'>('list'),[notice,setNotice]=useState('');
 const track=client.state?.current?.track;
 const [open,setOpen]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState('');
 const [speed,setSpeed]=useState(client.tools.state.speed),[minutes,setMinutes]=useState(30),[finish,setFinish]=useState(true),[now,setNow]=useState(Date.now());
 const panel=useRef<HTMLDialogElement>(null),trigger=useRef<HTMLButtonElement>(null);
 const [eqBands,setEqBands]=useState(client.tools.state.equalizer?.bands||[]);
 const value=client.tools.state,local=client.state?.output.id===client.clientId&&client.state.output.connected;
 const close=useCallback(()=>{panel.current?.close();setOpen(false);setView('list');trigger.current?.focus({preventScroll:true});},[]);
 useBackAction(open,close,true);
 useEffect(()=>{if(openAction){setView('list');setOpen(true);}},[openAction]);
 useEffect(()=>setSpeed(value.speed),[value.speed]);
 useEffect(()=>setEqBands(value.equalizer?.bands||[]),[JSON.stringify(value.equalizer?.bands)]);
 useEffect(()=>{if(!open)return;panel.current?.showModal();let active=true;
  const refresh=()=>{if(document.hidden)return;setNow(Date.now());void client.tools.refresh().catch(e=>{if(active)setError(e.message);});};refresh();
  const timer=setInterval(refresh,5000);document.addEventListener('visibilitychange',refresh);
  return()=>{active=false;clearInterval(timer);document.removeEventListener('visibilitychange',refresh);panel.current?.close();};
 },[open]);
 async function perform(patch:PlaybackToolsPatch){if(busy)return;setBusy(true);setError('');try{await client.tools.change(patch);}catch(e){setSpeed(value.speed);setError(e instanceof Error?e.message:'재생 설정 실패');}finally{setBusy(false);}}
 async function action(work:()=>Promise<unknown>){if(busy)return;setBusy(true);setError('');setNotice('');try{const result=await work();if(typeof result==='string')setNotice(result);}catch(e){if((e as Error).name!=='AbortError')setError(e instanceof Error?e.message:'작업 실패');}finally{setBusy(false);}}
 const timerLabel=value.waiting?'현재 곡이 끝나면 정지':value.deadline?`${Math.max(1,Math.ceil((value.deadline-now)/60000))}분 후 정지`:'꺼짐';
 return <>
  <button ref={trigger} className={`icon-button playback-tools-button ${value.deadline?'selected-control':''}`} aria-label="재생 설정·추가 작업" title="재생 설정·추가 작업" aria-haspopup="dialog" aria-expanded={open} disabled={!client.state?.current} onClick={()=>setOpen(v=>!v)}>{value.deadline?<Moon size={19}/>:<SlidersHorizontal size={19}/>}<small>{value.speed!==1?`${value.speed}×`:''}</small></button>
  {open&&<dialog className="playback-tools-dialog" ref={panel} aria-labelledby="playback-tools-title" onCancel={e=>{e.preventDefault();close();}} onClick={e=>{if(e.target===e.currentTarget){const box=e.currentTarget.getBoundingClientRect();if(e.clientX<box.left||e.clientX>box.right||e.clientY<box.top||e.clientY>box.bottom)close();}}}>
    <header>{view!=='list'&&<button className="icon-button" aria-label="추가 작업으로 돌아가기" onClick={()=>setView('list')}><ArrowLeft size={20}/></button>}<h2 id="playback-tools-title">{({list:'추가 작업',speed:'재생 속도',timer:'수면 타이머',eq:'이퀄라이저',details:'세부 정보'})[view]}</h2><button className="icon-button" aria-label="재생 설정 닫기" onClick={close}><X size={20}/></button></header>
    {!local&&<p className="muted">이 기기에서 재생할 때 사용할 수 있습니다.</p>}
    {error&&<p className="error" role="alert">{error}</p>}
    {notice&&<p className="small" role="status">{notice}</p>}
    {view==='list'&&<div className="playback-action-list">
      <button disabled={!local||!value.equalizer?.supported} onClick={()=>setView('eq')}><SlidersHorizontal size={20}/><span>이퀄라이저<small>{value.equalizer?.enabled?'켜짐':'꺼짐'}</small></span><ChevronRight size={18}/></button>
      <button disabled={!local} onClick={()=>setView('speed')}><Gauge size={20}/><span>재생 속도<small>{value.speed}×</small></span><ChevronRight size={18}/></button>
      <button disabled={!local} onClick={()=>setView('timer')}><Moon size={20}/><span>수면 타이머<small>{timerLabel}</small></span><ChevronRight size={18}/></button>
      <button disabled={!track} onClick={()=>setView('details')}><Info size={20}/><span>세부 정보</span><ChevronRight size={18}/></button>
      <button disabled={busy||!track} onClick={()=>void action(()=>webSearch(track!))}><Search size={20}/><span>웹 검색</span><ChevronRight size={18}/></button>
      <button disabled={busy||!track} onClick={()=>void action(()=>shareTrack(track!))}><Share2 size={20}/><span>공유<small>곡 정보</small></span><ChevronRight size={18}/></button>
      {api&&<button disabled={busy||!track?.available} onClick={()=>void action(()=>shareFile(api,track!))}><FileUp size={20}/><span>파일 공유<small>원본 음원</small></span><ChevronRight size={18}/></button>}
      {layoutAction&&<button onClick={()=>{close();layoutAction();}}><SlidersHorizontal size={20}/><span>재생 화면 레이아웃</span><ChevronRight size={18}/></button>}
    </div>}
    {view==='details'&&track&&<dl className="playing-detail-list">{[['곡',display(track.metadata.title)],['아티스트',display(track.metadata.artist)],['앨범',display(track.metadata.album)],['연도',display(track.metadata.year)],['시간',duration(track.metadata.duration)],['형식',display(track.metadata.codec)],['샘플레이트',track.metadata.sample_rate?`${track.metadata.sample_rate} Hz`:'—'],['비트 깊이',track.metadata.bit_depth?`${track.metadata.bit_depth} bit`:'—'],['비트레이트',track.metadata.bitrate?`${Math.round(Number(track.metadata.bitrate)/1000)} kbps`:'—'],['트랙 번호',display(track.metadata.track_number)],['오디오 처리',value.equalizer?.enabled&&local?'이퀄라이저 적용':'이퀄라이저 꺼짐']].map(([key,text])=><div key={key}><dt>{key}</dt><dd>{text}</dd></div>)}</dl>}
    {view==='eq'&&value.equalizer&&<fieldset disabled={busy||!local||!value.equalizer.supported}><legend>이 기기 이퀄라이저</legend>
      <label className="timer-finish"><input type="checkbox" checked={value.equalizer.enabled} onChange={e=>void perform({equalizer:{enabled:e.target.checked,bands:eqBands}})}/>이퀄라이저 사용</label>
      <div className="eq-bands">{value.equalizer.frequencies.map((f,i)=><label key={i}><span>{f>=1000?`${Math.round(f/100)/10}k`:Math.round(f)} Hz</span><input type="range" aria-label={`이퀄라이저 ${Math.round(f)} Hz`} min={value.equalizer!.min} max={value.equalizer!.max} step={.5} value={eqBands[i]??0} onChange={e=>setEqBands(old=>old.map((n,j)=>j===i?Number(e.target.value):n))} onPointerUp={()=>void perform({equalizer:{enabled:value.equalizer!.enabled,bands:eqBands}})} onKeyUp={()=>void perform({equalizer:{enabled:value.equalizer!.enabled,bands:eqBands}})}/><output>{eqBands[i]>0?'+':''}{eqBands[i]} dB</output></label>)}</div>
      <button onClick={()=>void perform({equalizer:{enabled:false,bands:value.equalizer!.bands.map(()=>0)}})}>기본값으로 초기화</button><small>음량을 낮춰 필터 증폭 여유를 확보합니다. 원본 파일은 변경하지 않습니다.</small>
    </fieldset>}
    {view==='speed'&&<fieldset disabled={busy||!local}><legend>재생 속도 <output>{speed.toFixed(2).replace(/0$/,'')}×</output></legend>
      <input type="range" aria-label="재생 속도" min={.5} max={2} step={.05} value={speed} onChange={e=>setSpeed(Number(e.target.value))} onPointerUp={()=>void perform({speed})} onKeyUp={()=>void perform({speed})}/>
      <div className="speed-presets">{[.5,.75,1,1.25,1.5,2].map(v=><button key={v} aria-pressed={value.speed===v} onClick={()=>void perform({speed:v})}>{v}×</button>)}</div><small>음높이를 유지합니다.</small>
    </fieldset>}
    {view==='timer'&&<fieldset disabled={busy||!local}><legend>수면 타이머 <span className="timer-status" role="status">{timerLabel}</span></legend>
      <div className="timer-duration"><label>시간 <input type="number" aria-label="수면 타이머 시간" min={1} max={180} value={minutes} onChange={e=>setMinutes(Number(e.target.value))}/> 분</label><div>{[15,30,60,90].map(v=><button key={v} aria-pressed={minutes===v} onClick={()=>setMinutes(v)}>{v}분</button>)}</div></div>
      <label className="timer-finish"><input type="checkbox" checked={finish} onChange={e=>setFinish(e.target.checked)}/>시간이 지나면 현재 곡 끝까지 재생</label>
      <div className="timer-actions">{value.deadline&&<button onClick={()=>void perform({minutes:0})}>타이머 취소</button>}<button className="primary" disabled={!Number.isFinite(minutes)||minutes<1||minutes>180} onClick={()=>void perform({minutes,finishTrack:finish})}>{value.deadline?'다시 시작':'타이머 시작'}</button></div>
    </fieldset>}
  </dialog>}
 </>;
}
