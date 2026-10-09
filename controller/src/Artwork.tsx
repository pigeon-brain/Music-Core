import { createContext, memo, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';
import {observeArtwork} from './artworkVisibility';
import { Disc3 } from 'lucide-react';
import {acquireArtwork, artworkKey, invalidateArtwork, recordArtworkDimensions} from './artworkCache';

const retryDelays=[500,2000,5000];

export const ArtworkAuth = createContext('');
export const ArtworkUser = createContext('');
export const ArtworkVisibility = createContext(true);

function Artwork({assetId, localUrl, label = '', className = '', size = 384}: {
  assetId?: string; localUrl?: string; label?: string; className?: string; size?: 384 | 960;
}) {
  const token = useContext(ArtworkAuth), user = useContext(ArtworkUser);
  const enabled = useContext(ArtworkVisibility);
  const url = localUrl || (assetId ? `/api/assets/${encodeURIComponent(assetId)}/artwork?size=${size}` : '');
  const key = artworkKey(url, token, user);
  const container = useRef<HTMLSpanElement>(null);
  const leaseRef = useRef<ReturnType<typeof acquireArtwork>|null>(null);
  const [visibility, setVisibility] = useState({near:false,onScreen:false});
  const visible=visibility.near;
  const [image, setImage] = useState({key: '', source: '',settled:false,retryable:false});
  const retries=useRef({key,attempts:0});
  const [revision,setRevision]=useState(0);
  useEffect(()=>{const update=()=>setRevision(n=>n+1);window.addEventListener('music-core-artwork-changed',update);return()=>window.removeEventListener('music-core-artwork-changed',update);},[]);
  useEffect(() => {
    if (container.current) return observeArtwork(container.current,(near,onScreen)=>setVisibility(old=>old.near===near&&old.onScreen===onScreen?old:{near,onScreen}));
  }, []);
  // A cached cover must be restored before paint, without a placeholder frame.
  useLayoutEffect(() => {
    if (!url || !visible || !enabled) {
      setImage({key: '', source: '',settled:false,retryable:false});
      return;
    }
    let active = true;
    if(retries.current.key!==key)retries.current={key,attempts:0};
    const lease = acquireArtwork(url, token, user, size,visibility.onScreen);
    leaseRef.current=lease;
    setImage({key, source: lease.source,settled:!!lease.source,retryable:false});
    void lease.loaded.then(source => { if (active) setImage({key, source,settled:true,retryable:lease.retryable()}); });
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
  return <span ref={container} className={`artwork ${className}`} aria-busy={pending}>
    {source ? <img src={source} alt={label} decoding="async" onLoad={event => {
      const image = event.currentTarget;
      // Count actual dimensions when a server ignores the requested size.
      recordArtworkDimensions(key, image.naturalWidth, image.naturalHeight);
    }} onError={event => {
      const failed = event.currentTarget.src;
      invalidateArtwork(key,failed);
      setImage(current => current.key === key && current.source === failed ? {key, source: '',settled:true,retryable:true} : current);
    }}/> : !pending&&<Disc3 aria-hidden="true" strokeWidth={1}/>}
  </span>;
}
export default memo(Artwork);
