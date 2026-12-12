import { createContext, memo, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';
import {observeArtwork} from './artworkVisibility';
import { Disc3, ImageOff } from 'lucide-react';
import {acquireArtwork, artworkKey, invalidateArtwork, recordArtworkDimensions, type ArtworkFailure} from './artworkCache';

const retryDelays=[500,2000,5000];

export const ArtworkAuth = createContext('');
export const ArtworkUser = createContext('');
export const ArtworkVisibility = createContext(true);
export const ArtworkNetwork = createContext(true);

export function artworkFailureLabel(failure:ArtworkFailure) {
  if(failure.reason==='http')return failure.status===401||failure.status===403?'표지 접근 권한을 확인하세요.':`표지를 불러오지 못했습니다 (${failure.status}).`;
  if(failure.reason==='timeout')return '표지 요청 시간이 초과됐습니다.';
  if(failure.reason==='invalid-payload')return '표지 이미지를 표시하지 못했습니다.';
  return '연결 문제로 표지를 불러오지 못했습니다.';
}

function Artwork({assetId, localUrl, label = '', className = '', size = 384, onFailure}: {
  assetId?: string; localUrl?: string; label?: string; className?: string; size?: 384 | 960; onFailure?:(failure:ArtworkFailure|null)=>void;
}) {
  const token = useContext(ArtworkAuth), user = useContext(ArtworkUser);
  const enabled = useContext(ArtworkVisibility), online = useContext(ArtworkNetwork);
  const url = localUrl || (online && assetId ? `/api/assets/${encodeURIComponent(assetId)}/artwork?size=${size}` : '');
  const key = artworkKey(url, token, user);
  const container = useRef<HTMLSpanElement>(null);
  const leaseRef = useRef<ReturnType<typeof acquireArtwork>|null>(null);
  const [visibility, setVisibility] = useState({near:false,onScreen:false});
  const visible=visibility.near;
  const [image, setImage] = useState<{key:string;source:string;settled:boolean;retryable:boolean;failure:ArtworkFailure|null}>({key: '', source: '',settled:false,retryable:false,failure:null});
  const retries=useRef({key,attempts:0});
  const [revision,setRevision]=useState(0);
  useEffect(()=>{const update=()=>{leaseRef.current?.invalidate();retries.current={key,attempts:0};setRevision(n=>n+1);};const retry=(event:Event)=>{if((event as CustomEvent<string>).detail===assetId)update();};window.addEventListener('music-core-artwork-changed',update);window.addEventListener('music-core-artwork-retry',retry);return()=>{window.removeEventListener('music-core-artwork-changed',update);window.removeEventListener('music-core-artwork-retry',retry);};},[key,assetId]);
  useEffect(()=>{onFailure?.(image.key===key?image.failure:null);},[image.key,image.failure,key,onFailure]);
  useEffect(() => {
    if (container.current) return observeArtwork(container.current,(near,onScreen)=>setVisibility(old=>old.near===near&&old.onScreen===onScreen?old:{near,onScreen}));
  }, []);
  // A cached cover must be restored before paint, without a placeholder frame.
  useLayoutEffect(() => {
    if (!url || !visible || !enabled) {
      setImage({key: '', source: '',settled:false,retryable:false,failure:null});
      return;
    }
    let active = true;
    if(retries.current.key!==key)retries.current={key,attempts:0};
    const lease = acquireArtwork(url, token, user, size,visibility.onScreen);
    leaseRef.current=lease;
    setImage({key, source: lease.source,settled:!!lease.source,retryable:false,failure:null});
    void lease.loaded.then(source => { if (active) {const outcome=lease.outcome();setImage({key, source,settled:true,retryable:lease.retryable(),failure:outcome.kind==='error'?outcome:null});} });
    return () => { active = false; leaseRef.current=null;lease.release(); };
  }, [key, url, token, user, visible, enabled, size,revision]);
  // Crossing the screen edge changes request priority, not the image lease.
  useLayoutEffect(()=>{leaseRef.current?.setVisible(visibility.onScreen);},[visibility.onScreen]);
  useEffect(()=>{
    if(!enabled||!visibility.onScreen||image.key!==key||!image.retryable)return;
    const delay=retryDelays[retries.current.attempts];
    if(delay===undefined)return;
    const timer=setTimeout(()=>{retries.current.attempts++;setRevision(n=>n+1);},delay);
    return()=>clearTimeout(timer);
  },[enabled,visibility.onScreen,image,key]);
  useEffect(()=>{
    if(image.key!==key||!image.retryable)return;
    const recover=()=>{retries.current={key,attempts:0};setRevision(n=>n+1);};
    window.addEventListener('online',recover);window.addEventListener('focus',recover);
    return()=>{window.removeEventListener('online',recover);window.removeEventListener('focus',recover);};
  },[image,key]);
  const source = visible && enabled && image.key === key ? image.source : '';
  const pending=!!url&&(!image.settled||image.key!==key);
  const failure=image.key===key?image.failure:null;
  return <span ref={container} className={`artwork ${className}`} aria-busy={pending} data-artwork-status={failure?'error':source?'image':pending?'pending':'absent'} title={failure?artworkFailureLabel(failure):undefined}>
    {source ? <img src={source} alt={label} decoding="async" onLoad={event => {
      const image = event.currentTarget;
      // Count actual dimensions when a server ignores the requested size.
      recordArtworkDimensions(key, image.naturalWidth, image.naturalHeight);
    }} onError={event => {
      const failed = event.currentTarget.src;
      invalidateArtwork(key,failed);
      setImage(current => current.key === key && current.source === failed ? {key, source: '',settled:true,retryable:true,failure:{kind:'error',reason:'invalid-payload',retryable:true}} : current);
    }}/> : !pending&&(failure?<ImageOff role="img" aria-label={artworkFailureLabel(failure)} strokeWidth={1.5}/>:<Disc3 aria-hidden="true" strokeWidth={1}/>)}
  </span>;
}
export default memo(Artwork);
