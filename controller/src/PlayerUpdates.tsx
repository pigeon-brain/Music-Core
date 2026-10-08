import {useEffect,useRef,useState} from 'react';
import {Download,X} from 'lucide-react';
import {connectionRequest} from './connectionBridge';
import {NativeEndpoint,nativeRequest} from './playback/NativeEndpoint';
import './playerUpdates.css';

type Release={version:string;published:boolean;notes:string[];platforms:string[]};
const releaseBase='https://github.com/kimwoo666/Music-Core/releases/tag/v';
function version(value:string){const match=/^(\d+)\.(\d+)\.(\d+)(?:-dev)?$/.exec(value);return match?match.slice(1).map(Number):null;}
export function newerVersion(candidate:string,current:string){
  const a=version(candidate),b=version(current);if(!a||!b)return false;
  for(let i=0;i<3;i++){if(a[i]!==b[i])return a[i]>b[i];}return false;
}
function release(value:unknown):Release{
  if(!value||typeof value!=='object')throw Error('업데이트 정보 형식을 확인하세요.');
  const r=value as Record<string,unknown>;
  if(typeof r.version!=='string'||!version(r.version)||typeof r.published!=='boolean'||!Array.isArray(r.notes)||r.notes.length>20||!r.notes.every(n=>typeof n==='string'&&n.length<=500)||!Array.isArray(r.platforms)||!r.platforms.every(p=>['windows','linux','android','web'].includes(p)))throw Error('업데이트 정보 형식을 확인하세요.');
  return {version:r.version,published:r.published,notes:r.notes,platforms:r.platforms};
}
export default function PlayerUpdates(){
  const [available,setAvailable]=useState<Release|null>(null),[notice,setNotice]=useState('');
  const request=useRef<AbortController|null>(null);
  useEffect(()=>{
    let alive=true;
    async function check(manual=false){
      request.current?.abort();const abort=new AbortController();request.current=abort;
      const timer=setTimeout(()=>abort.abort(),15000);
      try{
        const data=window.MusicCoreHost||NativeEndpoint.present()?await connectionRequest<unknown>('player-updates',undefined,abort.signal):await fetch('./assets/player-update.json',{signal:abort.signal,cache:'no-store',redirect:'error'}).then(async response=>{if(!response.ok)throw Error('업데이트 정보를 불러오지 못했습니다.');return response.json();});
        if(!alive||abort.signal.aborted)return;
        const next=release(data),platform=NativeEndpoint.present()?'android':window.MusicCoreHost?(window.MusicCoreDesktop?.platform==='win32'?'windows':'linux'):'web';
        if(next.published&&next.platforms.includes(platform)&&newerVersion(next.version,__MUSIC_CORE_VERSION__)){setAvailable(next);setNotice('');}
        else if(manual)setNotice('이 플레이어에 제공되는 새 업데이트가 없습니다.');
      }catch{if(alive&&manual&&request.current===abort)setNotice('업데이트 정보를 확인하지 못했습니다. 연결과 서버의 배포 정보를 확인하세요.');}
      finally{clearTimeout(timer);}
    }
    void check();const manual=()=>void check(true);window.addEventListener('music-core-check-update',manual);
    return()=>{alive=false;request.current?.abort();window.removeEventListener('music-core-check-update',manual);};
  },[]);
  async function download(){if(!available)return;const url=releaseBase+available.version;
    try{if(NativeEndpoint.present())await nativeRequest('open-external',{url});else if(window.MusicCoreHost)await connectionRequest('open-external',{url});else window.open(url,'_blank','noopener,noreferrer');}
    catch{setNotice('다운로드 페이지를 열지 못했습니다.');}
  }
  if(!available&&!notice)return null;
  return <aside className="player-updates" role="region" aria-label="플레이어 업데이트">
    <button className="icon-button update-close" aria-label="업데이트 알림 닫기" onClick={()=>{setAvailable(null);setNotice('');}}><X size={18}/></button>
    {available&&<><strong>Music Core {available.version}</strong><p>새 업데이트가 있습니다. 지금 사용 중인 버전으로 계속 듣거나, 다운로드해 설치할 수 있습니다.</p>{available.notes.length>0&&<ul>{available.notes.map((note,i)=><li key={i}>{note}</li>)}</ul>}<div className="row"><button className="primary" onClick={()=>void download()}><Download size={16}/>업데이트 다운로드</button><button onClick={()=>{setAvailable(null);setNotice('');}}>나중에</button></div></>}
    {notice&&<p role="status">{notice}</p>}
  </aside>;
}
