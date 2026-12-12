import {useEffect,useRef,useState} from 'react';
import {Download,X} from 'lucide-react';
import {connectionRequest} from './connectionBridge';
import {NativeEndpoint,nativeRequest} from './playback/NativeEndpoint';
import './playerUpdates.css';
import {usePlaybackPreferences} from './playback/preferences';

type Release={version:string;published:boolean;notes:string[];platforms:string[];installable:boolean};
type UpdateState={phase:'idle'|'downloading'|'ready'|'installing'|'error';percent:number;version?:string;message?:string;permissionRequired?:boolean;installerOpened?:boolean};
const releaseBase='https://github.com/kimwoo666/Music-Core-Next/releases/tag/v';
function version(value:string){const match=/^(\d+)\.(\d+)\.(\d+)(?:-dev)?$/.exec(value);return match?match.slice(1).map(Number):null;}
export function newerVersion(candidate:string,current:string){
  const a=version(candidate),b=version(current);if(!a||!b)return false;
  for(let i=0;i<3;i++){if(a[i]!==b[i])return a[i]>b[i];}return false;
}
function release(value:unknown):Release{
  if(!value||typeof value!=='object')throw Error('업데이트 정보 형식을 확인하세요.');
  const r=value as Record<string,unknown>;
  if(typeof r.version!=='string'||!version(r.version)||typeof r.published!=='boolean'||!Array.isArray(r.notes)||r.notes.length>20||!r.notes.every(n=>typeof n==='string'&&n.length<=500)||!Array.isArray(r.platforms)||!r.platforms.every(p=>['windows','linux','android','web'].includes(p)))throw Error('업데이트 정보 형식을 확인하세요.');
  return {version:r.version,published:r.published,notes:r.notes,platforms:r.platforms,installable:r.installable===true};
}
export default function PlayerUpdates(){
  const preferences=usePlaybackPreferences();
  useEffect(()=>{
    if(NativeEndpoint.present())void connectionRequest('playback-preferences',{restartPrevious:preferences.restartPrevious,restartPreviousSeconds:preferences.restartPreviousSeconds}).catch(()=>{});
  },[preferences.restartPrevious,preferences.restartPreviousSeconds]);
  const [available,setAvailable]=useState<Release|null>(null),[notice,setNotice]=useState('');
  const [state,setState]=useState<UpdateState>({phase:'idle',percent:0}),[busy,setBusy]=useState(false);
  const [checking,setChecking]=useState(false);
  const request=useRef<AbortController|null>(null);
  useEffect(()=>{
    let alive=true;
    async function check(manual=false){
      request.current?.abort();const abort=new AbortController();request.current=abort;
      setChecking(true);
      if(manual)setNotice('업데이트 정보를 확인하는 중입니다.');
      const timer=setTimeout(()=>abort.abort(),15000);
      try{
        const data=window.MusicCoreHost||NativeEndpoint.present()?await connectionRequest<unknown>('player-updates',undefined,abort.signal):await fetch('./assets/player-update.json',{signal:abort.signal,cache:'no-store',redirect:'error'}).then(async response=>{if(!response.ok)throw Error('업데이트 정보를 불러오지 못했습니다.');return response.json();});
        if(!alive||abort.signal.aborted)return;
        const next=release(data),platform=NativeEndpoint.present()?'android':window.MusicCoreHost?(window.MusicCoreDesktop?.platform==='win32'?'windows':'linux'):'web';
        if(next.published&&next.platforms.includes(platform)&&newerVersion(next.version,__MUSIC_CORE_VERSION__)){setAvailable(next);setNotice('');}
        else{setAvailable(null);setNotice(manual?'이 플레이어에 제공되는 새 업데이트가 없습니다.':'');}
      }catch{
        if(alive&&request.current===abort){
          setAvailable(null);
          if(manual)setNotice('업데이트 정보를 확인하지 못했습니다. 연결과 서버의 배포 정보를 확인하세요.');
        }
      }finally{
        clearTimeout(timer);
        if(alive&&request.current===abort)setChecking(false);
      }
    }
    void check();const manual=()=>void check(true);window.addEventListener('music-core-check-update',manual);
    return()=>{alive=false;request.current?.abort();window.removeEventListener('music-core-check-update',manual);};
  },[]);
  useEffect(()=>{
    if(!available?.installable)return;
    let alive=true,pending=false;
    async function read(){if(pending)return;pending=true;try{const value=await connectionRequest<UpdateState>('player-update-state');if(alive)setState(value);}catch{}finally{pending=false;}}
    void read();const timer=setInterval(()=>void read(),750);return()=>{alive=false;clearInterval(timer);};
  },[available?.installable,available?.version]);
  const phase=available?.installable&&state.version===available.version?state.phase:'idle';
  const earlierUpdateBusy=available?.installable&&state.version!==available.version&&
    (state.phase==='downloading'||state.phase==='installing');
  const downloadLabel=phase==='installing'?'업데이트 적용 중':available?.installable?'업데이트 다운로드':'다운로드 페이지 열기';
  async function download(){if(!available||checking||earlierUpdateBusy)return;setBusy(true);
    if(available.installable){try{setState(await connectionRequest<UpdateState>('player-update-download',{version:available.version}));setNotice('');}catch{setNotice('업데이트를 시작하지 못했습니다. 다시 확인해 주세요.');}finally{setBusy(false);}return;}
    const url=releaseBase+available.version;
    try{if(NativeEndpoint.present())await nativeRequest('open-external',{url});else if(window.MusicCoreHost)await connectionRequest('open-external',{url});else window.open(url,'_blank','noopener,noreferrer');}
    catch{setNotice('다운로드 페이지를 열지 못했습니다.');}
    finally{setBusy(false);}
  }
  async function install(){if(!available||checking||phase!=='ready')return;setBusy(true);try{
    const value=await connectionRequest<UpdateState>('player-update-install',{version:available.version});setState(value);
    setNotice(value.permissionRequired?'Android 설정에서 이 앱의 설치를 허용한 뒤, 돌아와서 업데이트 적용을 다시 누르세요.':value.installerOpened?'시스템 설치 화면에서 업데이트를 확인하세요. 기존 앱과 저장된 데이터는 유지됩니다.':'');
  }catch{setNotice('업데이트를 적용하지 못했습니다. 기존 앱으로 계속 사용할 수 있습니다.');}finally{setBusy(false);}
  }
  function dismiss(){
    request.current?.abort();request.current=null;
    setChecking(false);setAvailable(null);setNotice('');
  }
  if(!available&&!notice)return null;
  return <aside className="player-updates" role="region" aria-label="플레이어 업데이트">
    <button className="icon-button update-close" aria-label="업데이트 알림 닫기" onClick={dismiss}><X size={18}/></button>
    {available&&<><strong>Music Core {available.version}</strong><p>{available.installable?'업데이트 파일을 받고 기존 앱을 교체합니다. 연결 설정과 저장한 음악은 유지됩니다.':'새 업데이트가 있습니다. 다운로드 페이지에서 설치 파일을 받을 수 있습니다.'}</p>{available.notes.length>0&&<ul>{available.notes.map((note,i)=><li key={i}>{note}</li>)}</ul>}
    {phase==='downloading'&&<p role="status">업데이트 다운로드 중 · {state.percent}%</p>}
    {earlierUpdateBusy&&<p role="status">진행 중인 업데이트 작업이 끝나면 이 버전을 받을 수 있습니다.</p>}
    {phase==='error'&&<p role="alert">{state.message}</p>}
    <div className="row">{phase==='ready'?<button className="primary" disabled={busy||checking} onClick={()=>void install()}>{NativeEndpoint.present()?'업데이트 적용':'업데이트 적용 후 다시 시작'}</button>:<button className="primary" disabled={busy||checking||earlierUpdateBusy||phase==='downloading'||phase==='installing'} onClick={()=>void download()}><Download size={16}/>{downloadLabel}</button>}<button onClick={dismiss}>나중에</button></div></>}
    {notice&&<p role="status">{notice}</p>}
  </aside>;
}
