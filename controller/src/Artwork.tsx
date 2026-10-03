import { createContext, memo, useContext, useEffect, useRef, useState } from 'react';
import {observeArtwork} from './artworkVisibility';
import { Disc3 } from 'lucide-react';
import {acquireArtwork, artworkKey, recordArtworkDimensions} from './artworkCache';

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
  const [visible, setVisible] = useState(false);
  const [image, setImage] = useState({key: '', source: ''});
  const [revision,setRevision]=useState(0);
  useEffect(()=>{const update=()=>setRevision(n=>n+1);window.addEventListener('music-core-artwork-changed',update);return()=>window.removeEventListener('music-core-artwork-changed',update);},[]);
  useEffect(() => {
    if (container.current) return observeArtwork(container.current,setVisible);
  }, []);
  useEffect(() => {
    if (!url || !visible || !enabled) {
      setImage({key: '', source: ''});
      return;
    }
    let active = true;
    const lease = acquireArtwork(url, token, user, size);
    setImage({key, source: lease.source});
    void lease.loaded.then(source => { if (active) setImage({key, source}); });
    return () => { active = false; lease.release(); };
  }, [key, url, token, user, visible, enabled, size,revision]);
  const source = visible && enabled && image.key === key ? image.source : '';
  return <span ref={container} className={`artwork ${className}`}>
    {source ? <img src={source} alt={label} decoding="async" onLoad={event => {
      const image = event.currentTarget;
      // Count actual dimensions when a server ignores the requested size.
      recordArtworkDimensions(key, image.naturalWidth, image.naturalHeight);
    }} onError={event => {
      const failed = event.currentTarget.src;
      setImage(current => current.key === key && current.source === failed ? {key, source: ''} : current);
    }}/> : <Disc3 aria-hidden="true" strokeWidth={1}/>}
  </span>;
}
export default memo(Artwork);
