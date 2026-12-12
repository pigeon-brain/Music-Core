import {useCallback,useContext,useEffect,useRef,useState} from 'react';
import {X} from 'lucide-react';
import {AlbumActions} from '../AlbumActions';
import {ArtworkAuth,ArtworkUser} from '../Artwork';
import {loadOriginalArtwork} from './originalArtwork';
import {OriginalCoverCanvas} from './OriginalCoverCanvas';
import type {Api} from './types';

function OriginalCover({assetId,label,api}:{assetId:string;label:string;api:Api}) {
 const token=useContext(ArtworkAuth),user=useContext(ArtworkUser);
 const [retry,setRetry]=useState(0),[revision,setRevision]=useState(0);
 const identity=JSON.stringify([assetId,token,user,retry,revision]);
 const [image,setImage]=useState<{identity:string;source:string;error:string;ready:boolean;original?:{blob:Blob;width:number;height:number}}>({identity:'',source:'',error:'',ready:false});
 const lease=useRef<ReturnType<typeof loadOriginalArtwork>|null>(null);
 useEffect(()=>{const changed=()=>setRevision(n=>n+1);window.addEventListener('music-core-artwork-changed',changed);return()=>window.removeEventListener('music-core-artwork-changed',changed);},[]);
 useEffect(()=>{
  let active=true;
  const request=loadOriginalArtwork(assetId,token,user);
  lease.current=request;
  setImage({identity,source:'',error:'',ready:false});
  void request.loaded.then(source=>{if(active)setImage({identity,source,error:'',ready:false,original:request.original??undefined});}).catch(error=>{
   if(active)setImage({identity,source:'',error:error instanceof Error&&error.message==='원본 커버가 없습니다.'?error.message:'원본 커버를 불러오지 못했습니다.',ready:false});
  });
  return()=>{active=false;request.release();if(lease.current===request)lease.current=null;};
 },[assetId,token,user,api,identity]);
 const current=image.identity===identity?image:null;
 return <span className="artwork cover-lightbox-artwork" aria-busy={!current?.error&&!current?.ready}>
  {current?.source&&(current.original&&current.original.width*current.original.height>20_000_000
   ?<OriginalCoverCanvas key={identity} original={current.original} source={current.source} label={label}
     onReady={()=>setImage(value=>value.identity===identity?{...value,error:'',ready:true}:value)}
     onError={()=>setImage(value=>value.identity===identity?{...value,error:'이 브라우저에서 큰 원본을 표시하지 못했습니다.',ready:false}:value)}/>
   :<img src={current.source} alt={label} decoding="async" onLoad={()=>setImage(value=>value.identity===identity?{...value,ready:true}:value)} onError={()=>{
     lease.current?.release();setImage({identity,source:'',error:'원본 커버를 표시하지 못했습니다.',ready:false});
   }}/>) }
  {!current?.ready&&<span style={{position:'absolute',padding:24,textAlign:'center'}}>
   {current?.error?<><span role="alert">{current.error}</span><br/>{current.source&&<><a href={current.source} download="cover-original.jpg">원본 파일 저장</a><br/></>}<button onClick={()=>setRetry(n=>n+1)}>다시 시도</button></>:<span role="status">원본 커버 불러오는 중…</span>}
  </span>}
 </span>;
}

export default function CoverLightbox({assetId,label,close,api}:{assetId:string;label:string;close:()=>void;api:Api}){
 const dialog=useRef<HTMLDialogElement>(null);
 const [menu,setMenu]=useState<{x:number;y:number}|null>(null);
 const closeMenu=useCallback(()=>setMenu(null),[]);
 useEffect(()=>{setMenu(null);},[assetId,api]);
 useEffect(()=>{const element=dialog.current!,previous=document.activeElement;element.showModal();return()=>{element.close();if(previous instanceof HTMLElement&&previous.isConnected)previous.focus({preventScroll:true});};},[]);
 return <dialog className="cover-lightbox" ref={dialog} aria-label="앨범 커버 확대" onCancel={e=>{e.preventDefault();close();}}
  onKeyDown={e=>{if(e.key==='Escape'){e.stopPropagation();e.preventDefault();close();}}} onContextMenu={e=>e.stopPropagation()}
  onClick={e=>{if(e.target===e.currentTarget)close();}}>
  <button className="icon-button cover-lightbox-close" aria-label="커버 확대 닫기" onClick={close}><X size={24}/></button>
  <span className="album-artwork-actions" onContextMenu={e=>{e.preventDefault();e.stopPropagation();setMenu({x:e.clientX,y:e.clientY});}}>
   <OriginalCover api={api} assetId={assetId} label={label}/>
  </span>
  {menu&&<AlbumActions api={api} assetId={assetId} label={label} point={menu} close={closeMenu}/>}
 </dialog>;
}
