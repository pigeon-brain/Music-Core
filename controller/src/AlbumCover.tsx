import {RefreshCw} from 'lucide-react';
import {artworkFailureLabel} from './Artwork';
import type {ArtworkFailure} from './artworkCache';
import {useCallback,useState} from 'react';
import AlbumArtwork from './AlbumActions';
import CoverLightbox from './playback/CoverLightbox';
import {useBackAction} from './useBackAction';
import type {Api} from './playback/types';

export default function AlbumCover({api,assetId,label=''}:{api:Api;assetId?:string;label?:string}){
  const [expanded,setExpanded]=useState(false);
  const [failure,setFailure]=useState<ArtworkFailure|null>(null);
  const close=useCallback(()=>setExpanded(false),[]);
  useBackAction(expanded,close,true);
  return <>
    <div className="heading-art album-cover-frame"><button type="button" className="album-cover-button" aria-label={`${label||'앨범'} 커버 확대`} aria-haspopup="dialog" disabled={!assetId} onClick={()=>setExpanded(true)}>
      <AlbumArtwork api={api} assetId={assetId} label={label} className="album-cover-image" onFailure={setFailure}/>
    </button>{failure&&<div className="album-cover-error"><span role="status">{artworkFailureLabel(failure)}</span><button type="button" className="album-cover-retry" onClick={()=>{if(assetId)window.dispatchEvent(new CustomEvent('music-core-artwork-retry',{detail:assetId}));}}><RefreshCw size={14}/>다시 불러오기</button></div>}</div>
    {expanded&&assetId&&<CoverLightbox api={api} assetId={assetId} label={label} close={close}/>}
  </>;
}
