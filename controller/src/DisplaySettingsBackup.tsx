import {useEffect,useRef,useState} from 'react';
import {Download,Upload,RotateCcw} from 'lucide-react';
import {useDisplayPreferences,albumCoverSizeDefault,displayPreferenceEvent} from './displayPreferences';
import {NativeEndpoint,nativeRequest} from './playback/NativeEndpoint';
import {parseDisplayBackup,applyDisplayBackup,type DisplayBackup} from './settingsBackup';
import {readPlaybackPreferences,playbackPreferenceEvent} from './playback/preferences';

export default function DisplaySettingsBackup({pageSize}:{pageSize:number}) {
  const display=useDisplayPreferences(),input=useRef<HTMLInputElement>(null),life=useRef(new AbortController());
  const [pending,setPending]=useState<DisplayBackup|null>(null),[busy,setBusy]=useState(false),[notice,setNotice]=useState(''),[error,setError]=useState('');
  useEffect(()=>{const abort=new AbortController();life.current=abort;return()=>abort.abort();},[]);
  async function work(action:()=>Promise<void>){setBusy(true);setError('');setNotice('');setPending(null);try{await action();}catch(e){if(!life.current.signal.aborted)setError(e instanceof Error?e.message:'파일을 확인하세요.');}finally{if(!life.current.signal.aborted)setBusy(false);}}
  async function save(){
    const text=JSON.stringify({format:'music-core-display-settings',version:3,created:new Date().toISOString(),preferences:{pageSize,collapsed:display.collapsed,albumView:display.view,coverSize:display.coverSize,playback:readPlaybackPreferences()}},null,2);
    const filename=`music-core-display-${new Date().toISOString().slice(0,10)}.json`;
    if(NativeEndpoint.present()){
      const r=await nativeRequest<{cancelled?:boolean}>('document-save',{format:'display-settings',filename,text},life.current.signal,600000);
      if(!life.current.signal.aborted)setNotice(r.cancelled?'저장을 취소했습니다.':'화면·재생 설정을 저장했습니다.');
    }else{
      const url=URL.createObjectURL(new Blob([text],{type:'application/json;charset=utf-8'})),link=document.createElement('a');link.href=url;link.download=filename;link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);setNotice('설정 파일 다운로드를 시작했습니다.');
    }
  }
  async function choose(){
    if(!NativeEndpoint.present()){input.current?.click();return;}
    await work(async()=>{const value=await nativeRequest<{cancelled?:boolean;content_base64:string}>('document-settings-open',undefined,life.current.signal,600000);if(value.cancelled||life.current.signal.aborted)return;
      if(value.content_base64.length>22000)throw Error('화면 설정 파일은 16KiB까지 불러올 수 있습니다.');
      const text=new TextDecoder('utf-8',{fatal:true}).decode(Uint8Array.from(atob(value.content_base64),c=>c.charCodeAt(0)));setPending(parseDisplayBackup(text));});
  }
  function apply(value:DisplayBackup){try{applyDisplayBackup(value,localStorage);window.dispatchEvent(new Event(displayPreferenceEvent));window.dispatchEvent(new Event('music-core-page-size'));if(value.version>=2)window.dispatchEvent(new Event(playbackPreferenceEvent));setPending(null);setError('');setNotice('설정을 적용했습니다.');}catch{setError('이 기기에 설정을 저장하지 못했습니다. 기존 설정을 확인하세요.');}}
  return <section className="settings-card settings-backup"><h2>화면·재생 설정 백업·복원</h2><p className="settings-intro">표시 개수·메뉴·앨범 보기·커버 크기·이전 버튼·믹스 곡 수·화면 유지를 파일로 옮깁니다. 서버 연결·로그인·음악·재생목록은 포함하지 않습니다.</p>
    <input ref={input} type="file" accept=".json,application/json" hidden onChange={e=>{const file=e.target.files?.[0];e.target.value='';if(file)void work(async()=>{if(file.size>16384)throw Error('화면 설정 파일은 16KiB까지 불러올 수 있습니다.');const text=await file.text();if(!life.current.signal.aborted)setPending(parseDisplayBackup(text));});}}/>
    <div className="row"><button disabled={busy} onClick={()=>void work(save)}><Download size={17}/>파일로 저장</button><button disabled={busy} onClick={()=>void choose()}><Upload size={17}/>파일 불러오기</button><button disabled={busy} onClick={()=>{setError('');setNotice('');setPending({format:'music-core-display-settings',version:1,created:new Date().toISOString(),preferences:{pageSize:100,collapsed:false,albumView:'grid',coverSize:albumCoverSizeDefault}});}}><RotateCcw size={17}/>화면 설정 초기화</button></div>
    {pending&&<div className="settings-restore-preview"><strong>적용할 설정</strong><p>한 페이지 {pending.preferences.pageSize}개 · 메뉴 {pending.preferences.collapsed?'접기':'펼치기'} · 앨범 {{grid:'그리드',stack:'디스크 스택',list:'목록'}[pending.preferences.albumView]}{pending.preferences.coverSize!==undefined?` · 커버 ${pending.preferences.coverSize}px`:''}</p>{pending.preferences.playback&&<p>이전 버튼 다시 시작 {pending.preferences.playback.restartPrevious?'켜기':'끄기'} · 기준 {pending.preferences.playback.restartPreviousSeconds}초 · 믹스 {pending.preferences.playback.mixCount}곡 · 화면 유지 {pending.preferences.playback.keepScreenAwake?'켜기':'끄기'}</p>}<div className="row"><button className="primary" onClick={()=>apply(pending)}><RotateCcw size={16}/>이 설정 적용</button><button onClick={()=>setPending(null)}>취소</button></div></div>}
    {notice&&<p role="status">{notice}</p>}{error&&<p className="error" role="alert">{error}</p>}
  </section>;
}
