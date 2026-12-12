import {useContext,useEffect,useRef,useState} from 'react';
import {ImageOff,ListMusic} from 'lucide-react';
import Artwork,{ArtworkUser,ArtworkAuth} from './Artwork';
import {observeArtwork} from './artworkVisibility';
import {smartPreviewQuery,validSmartLimit} from './smartPreview';
import type {Api} from './playback/types';
import type {Playlist,Track} from './types';
import './playlistArtwork.css';

// Preview only the first selected track, with bounded catalog concurrency.
let running=0;
const waiting:(()=>void)[]=[];
function drain(){while(running<2&&waiting.length)waiting.shift()!();}
export function playlistCoverRequest<T>(signal:AbortSignal,work:()=>Promise<T>):Promise<T>{
  return new Promise((resolve,reject)=>{
    const cancel=()=>{const i=waiting.indexOf(start);if(i>=0)waiting.splice(i,1);reject(new DOMException('Aborted','AbortError'));};
    const start=()=>{signal.removeEventListener('abort',cancel);if(signal.aborted){cancel();return;}running++;
      void Promise.resolve().then(work).then(resolve,reject).finally(()=>{running--;drain();});};
    if(signal.aborted){cancel();return;}
    signal.addEventListener('abort',cancel,{once:true});waiting.push(start);drain();
  });
}

export default function PlaylistArtwork({api,playlist,reload=0}:{api:Api;playlist:Playlist;reload?:number}){
  const root=useRef<HTMLSpanElement>(null),[near,setNear]=useState(false);
  const user=useContext(ArtworkUser),auth=useContext(ArtworkAuth);
  const invalid=playlist.kind==='SMART'&&!validSmartLimit(playlist.limit);
  const query=playlist.kind==='SMART'&&!invalid?JSON.stringify(smartPreviewQuery(playlist.rule,playlist.sort_by,playlist.limit,0,1)):'';
  const key=JSON.stringify([playlist.id,playlist.version,query,user,auth,reload]);
  const [result,setResult]=useState<{api:Api;key:string;asset?:string;error?:boolean}|null>(null);
  useEffect(()=>root.current?observeArtwork(root.current,visible=>setNear(visible)):undefined,[]);
  useEffect(()=>{
    if(!near||!query||(result?.key===key&&result.api===api))return;
    const abort=new AbortController();
    void playlistCoverRequest(abort.signal,()=>api<{items:Track[]}>('/catalog/query','POST',JSON.parse(query),{signal:abort.signal}))
      .then(page=>{if(!abort.signal.aborted)setResult({api,key,asset:page.items[0]?.id});})
      .catch(()=>{if(!abort.signal.aborted)setResult({api,key,error:true});});
    return()=>abort.abort();
  },[api,key,near,query,result]);
  const current=result?.key===key&&result.api===api?result:null;
  const asset=playlist.kind==='STATIC'?playlist.entries[0]:current?.asset;
  const pending=playlist.kind==='SMART'&&!invalid&&!current;
  const failed=invalid||current?.error;
  const label=failed?'재생목록 표지를 불러오지 못했습니다.':playlist.kind==='SMART'?'조건에 맞는 곡이 없습니다.':'비어 있는 재생목록';
  return <span ref={root} className="playlist-card-cover" aria-busy={pending}>
    {asset?<Artwork assetId={asset} label={playlist.name}/>:<span className="artwork" title={pending?undefined:label}>
      {!pending&&(failed?<ImageOff role="img" aria-label={label}/>:<ListMusic role="img" aria-label={label}/>)}
    </span>}
  </span>;
}
