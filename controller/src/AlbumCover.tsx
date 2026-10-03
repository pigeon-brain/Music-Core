import {useCallback,useState} from 'react';
import AlbumArtwork from './AlbumActions';
import CoverLightbox from './playback/CoverLightbox';
import {useBackAction} from './useBackAction';
import type {Api} from './playback/types';

export default function AlbumCover({api,assetId,label=''}:{api:Api;assetId?:string;label?:string}){
  const [expanded,setExpanded]=useState(false);
  const close=useCallback(()=>setExpanded(false),[]);
  useBackAction(expanded,close,true);
  return <>
    <button type="button" className="heading-art album-cover-button" aria-label={`${label||'앨범'} 커버 확대`} aria-haspopup="dialog" disabled={!assetId} onClick={()=>setExpanded(true)}>
      <AlbumArtwork api={api} assetId={assetId} label={label} className="album-cover-image"/>
    </button>
    {expanded&&assetId&&<CoverLightbox api={api} assetId={assetId} label={label} close={close}/>}
  </>;
}
