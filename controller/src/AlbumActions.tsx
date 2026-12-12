import type {ArtworkFailure} from './artworkCache';
import {useCallback,useContext,useEffect,useState} from 'react';
import {createPortal} from 'react-dom';
import {FolderOpen,Copy,Download,Trash2,RotateCcw,Settings2,Info,ImagePlus,Play,ListStart,ListEnd,Shuffle,Check} from 'lucide-react';
import Artwork,{ArtworkAuth,ArtworkUser} from './Artwork';
import {clearArtworkCache} from './artworkCache';
import {connectionRequest,playerConnection,isDirectConnection} from './connectionBridge';
import {fetchOriginalArtwork} from './playback/originalArtwork';
import {originalArtworkDimensions} from './playback/originalArtworkDimensions';
import PlayerMenu from './playback/PlayerMenu';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {queueAlbum} from './albumQueueActions';
import AlbumProperties from './AlbumProperties';
import InlinePreferences,{type InlinePreference} from './InlinePreferences';
import './albumActions.css';
import HoldQueueButton from './HoldQueueButton';

function AlbumActions({assetId,label,api,point,close,albumId,changed,playback}:{assetId:string;label:string;api:Api;point:{x:number;y:number};close:()=>void;albumId?:string;changed?:()=>void;playback?:PlaybackClient}){
 const direct=isDirectConnection(),localFiles=playerConnection?.kind==='files';
 const token=useContext(ArtworkAuth),user=useContext(ArtworkUser);
 const [state,setState]=useState<{hidden:boolean;version:number}|null>(null),[busy,setBusy]=useState(false),[error,setError]=useState(''),[notice,setNotice]=useState('');
 const [properties,setProperties]=useState<'properties'|'artwork'|null>(null),[rating,setRating]=useState<InlinePreference|null>(null),[releaseId,setReleaseId]=useState(albumId||'');
 const [shuffle,setShuffle]=useState(false);
 useEffect(()=>{const abort=new AbortController();void (albumId?Promise.resolve({release_id:albumId}):api<{release_id:string}>(`/assets/${encodeURIComponent(assetId)}/album-identity`,'GET',undefined,{signal:abort.signal})).then(async v=>{if(abort.signal.aborted)return;setReleaseId(v.release_id);const value=await api<InlinePreference>(`/browse/albums/${encodeURIComponent(v.release_id)}/preferences`,'GET',undefined,{signal:abort.signal});if(!abort.signal.aborted)setRating(value);}).catch(e=>{if(!abort.signal.aborted)setError(e.message);});return()=>abort.abort();},[api,assetId,albumId]);
 useEffect(()=>{const abort=new AbortController();void api<typeof state>(`/assets/${assetId}/artwork-state`,'GET',undefined,{signal:abort.signal}).then(setState).catch(e=>{if(!abort.signal.aborted)setError(e.message);});return()=>abort.abort();},[api,assetId]);
 async function act(work:()=>Promise<void>){if(busy)return;setBusy(true);setError('');try{await work();}catch(e){setError(e instanceof Error?e.message:'작업 실패');}finally{setBusy(false);}}
 async function queue(mode:'play'|'next'|'last',held=false){if(!playback||!releaseId)return;await queueAlbum(api,playback,releaseId,mode,shuffle||held);close();}
 async function image(action:'copy'|'save'){
  const signal=AbortSignal.timeout(15000);
  const blob=await fetchOriginalArtwork(assetId,token,user,signal);
  const {width,height}=await originalArtworkDimensions(blob,signal);
  if(action==='copy'&&width*height>20_000_000)throw Error('이 크기의 사진은 복사할 수 없습니다. 원본 사진 저장을 사용하세요.');
  if(window.MusicCoreHost){
   const content=await new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result).split(',')[1]);reader.onerror=()=>reject(Error('사진 읽기 실패'));reader.readAsDataURL(blob);});
   const result=await connectionRequest<{cancelled?:boolean}>(`image-${action}`,{content_base64:content,mime:blob.type,name:label});
   if(!result.cancelled)setNotice(action==='copy'?'사진을 복사했습니다.':'사진을 저장했습니다.');
  }else if(action==='copy'){
   const bitmap=await createImageBitmap(blob);const canvas=document.createElement('canvas');canvas.width=bitmap.width;canvas.height=bitmap.height;canvas.getContext('2d')!.drawImage(bitmap,0,0);bitmap.close();
   const png=await new Promise<Blob>((resolve,reject)=>canvas.toBlob(v=>v?resolve(v):reject(Error('사진 변환 실패')),'image/png'));
   if(!navigator.clipboard?.write)throw Error('이 브라우저는 사진 복사를 지원하지 않습니다. 사진 저장을 사용하세요.');
   await navigator.clipboard.write([new ClipboardItem({'image/png':png})]);setNotice('사진을 복사했습니다.');
  }else{
   const url=URL.createObjectURL(blob),a=document.createElement('a');a.href=url;a.download=(label.replace(/[<>:"/\\|?*\x00-\x1f]/g,'_')||'cover')+'.'+(blob.type==='image/jpeg'?'jpg':blob.type==='image/png'?'png':'webp');a.click();setTimeout(()=>URL.revokeObjectURL(url),30000);setNotice('사진 저장을 시작했습니다.');
  }
 }
 async function visibility(){if(!state)return;const value=await api<typeof state>(`/assets/${assetId}/artwork-state`,'PATCH',{hidden:!state.hidden,expected_version:state.version});setState(value);clearArtworkCache();window.dispatchEvent(new Event('music-core-artwork-changed'));setNotice(value?.hidden?'앨범 커버 표시를 제거했습니다.':'앨범 커버를 복원했습니다.');}
 async function reveal(mapping=false){const location=await api(`/assets/${assetId}/file-location`);const result=await connectionRequest<{cancelled?:boolean;mapping_required?:boolean;path?:string}>(mapping?'file-mapping':'file-reveal',location);if(result.mapping_required)setNotice(`PC에서 원본 폴더에 접근할 수 없습니다. 파일 위치 연결 변경을 사용하세요. 원본: ${result.path||''}`);else if(result.cancelled)setNotice('취소했습니다.');else if(mapping)setNotice('이 PC의 파일 위치를 저장했습니다.');else close();}
 if(properties)return <AlbumProperties api={api} assetId={assetId} albumId={releaseId||albumId} label={label} initial={properties} close={close} changed={()=>{changed?.();window.dispatchEvent(new Event('music-core-album-preferences-changed'));}}/>;
 return <PlayerMenu point={point} close={close} label="앨범 메뉴"><p>{label}</p>
  {playback&&<><button role="menuitem" disabled={busy||playback.busy||!releaseId} onClick={()=>void act(()=>queue('play'))}><Play size={16}/>지금 재생</button>
   <HoldQueueButton role="menuitem" title="다음에 재생" disabled={busy||playback.busy||!releaseId} action={held=>void act(()=>queue('next',held))}><ListStart size={16}/>다음에 재생</HoldQueueButton>
   <HoldQueueButton role="menuitem" title="마지막에 추가" disabled={busy||playback.busy||!releaseId} action={held=>void act(()=>queue('last',held))}><ListEnd size={16}/>마지막에 추가</HoldQueueButton>
   <button className="album-menu-shuffle" role="menuitemcheckbox" aria-checked={shuffle} disabled={busy||playback.busy} onClick={()=>setShuffle(v=>!v)}><Shuffle size={16}/>앨범 곡 순서 섞기{shuffle&&<Check className="album-menu-check" size={16}/>}</button><hr/></>}
  {rating&&<div className="album-menu-rating"><span>앨범 평점 · 좋아요</span><InlinePreferences api={api} path={`/browse/albums/${encodeURIComponent(releaseId)}/preferences`} label={label} value={rating} alwaysVisible changed={v=>{setRating(v);changed?.();window.dispatchEvent(new Event('music-core-album-preferences-changed'));}}/></div>}
  <button role="menuitem" onClick={()=>setProperties('properties')}><Info size={16}/>속성 · 태그</button>
  {!direct&&<button role="menuitem" onClick={()=>setProperties('artwork')}><ImagePlus size={16}/>커버 직접 지정</button>}<hr/>
  {window.MusicCoreHost&&(!direct||localFiles)&&<><button role="menuitem" disabled={busy} onClick={()=>void act(()=>reveal())}><FolderOpen size={16}/>파일 위치 보기</button>{!localFiles&&<button role="menuitem" disabled={busy} onClick={()=>void act(()=>reveal(true))}><Settings2 size={16}/>파일 위치 연결 변경</button>}<hr/></>}
  <button role="menuitem" disabled={busy||!state||state.hidden} onClick={()=>void act(()=>image('copy'))}><Copy size={16}/>사진 복사</button>
  <button role="menuitem" disabled={busy||!state||state.hidden} onClick={()=>void act(()=>image('save'))}><Download size={16}/>원본 사진 저장</button>
  {!direct&&<button role="menuitem" disabled={busy||!state} onClick={()=>void act(visibility)}>{state?.hidden?<RotateCcw size={16}/>:<Trash2 size={16}/>}사진 {state?.hidden?'복원':'제거'}</button>}
  {error&&<p className="album-action-error" role="alert">{error}</p>}{notice&&<p className="album-action-notice" role="status">{notice}</p>}
 </PlayerMenu>;
}

export default function AlbumArtwork({api,assetId,label='',className='',size=384,onFailure}:{api:Api;assetId?:string;label?:string;className?:string;size?:384|960;onFailure?:(failure:ArtworkFailure|null)=>void}){
 const [menu,setMenu]=useState<{x:number;y:number;target:Element}|null>(null);const close=useCallback(()=>setMenu(null),[]);
 return <><span className="album-artwork-actions" onContextMenu={e=>{if(!assetId)return;e.preventDefault();e.stopPropagation();setMenu({x:e.clientX,y:e.clientY,target:e.currentTarget.closest('dialog')||document.body});}}>
  <Artwork assetId={assetId} label={label} className={className} size={size} onFailure={onFailure}/>
 </span>{menu&&assetId&&createPortal(<AlbumActions assetId={assetId} label={label} api={api} point={menu} close={close}/>,menu.target)}</>;
}
export {AlbumActions};
