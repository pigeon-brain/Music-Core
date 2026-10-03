import {useEffect,useRef} from 'react';
import {X} from 'lucide-react';
import AlbumArtwork from '../AlbumActions';
import type {Api} from './types';
export default function CoverLightbox({assetId,label,close,api}:{assetId:string;label:string;close:()=>void;api:Api}){
 const dialog=useRef<HTMLDialogElement>(null);
 useEffect(()=>{const element=dialog.current!,previous=document.activeElement;element.showModal();return()=>{element.close();if(previous instanceof HTMLElement&&previous.isConnected)previous.focus({preventScroll:true});};},[]);
 return <dialog className="cover-lightbox" ref={dialog} aria-label="앨범 커버 확대" onCancel={e=>{e.preventDefault();close();}}
  onKeyDown={e=>{if(e.key==='Escape'){e.stopPropagation();e.preventDefault();close();}}} onContextMenu={e=>e.stopPropagation()}
  onClick={e=>{if(e.target===e.currentTarget)close();}}>
  <button className="icon-button cover-lightbox-close" aria-label="커버 확대 닫기" onClick={close}><X size={24}/></button>
  <AlbumArtwork api={api} assetId={assetId} size={960} label={label} className="cover-lightbox-artwork"/>
 </dialog>;
}
