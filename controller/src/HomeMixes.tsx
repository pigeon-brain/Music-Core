import {memo,useEffect,useRef,useState} from 'react';
import {CalendarDays,History,Radio,ChevronRight,Disc3,Heart,Music2,Play,SlidersHorizontal,Star,X} from 'lucide-react';
import Artwork from './Artwork';
import type {Album} from './AlbumBrowser';
import type {Api} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {display,duration,type Track} from './types';
import {albumTaste,decadeRule,decades,homeAlbumMix,homeTrackMix,tasteRule,tasteSort,type Taste} from './homeMix';
import {installHomeAlbumScroll} from './homeAlbumScroll';
import './homeMixes.css';

const tabs:{key:Taste;label:string}[]=[{key:'new-unheard',label:'처음 듣기'},{key:'rediscover',label:'다시 듣기'},{key:'favorite',label:'좋아요 곡'},{key:'rated',label:'높은 별점 곡'},{key:'favorite-albums',label:'좋아요 앨범'},{key:'rated-albums',label:'높은 별점 앨범'}];
const HomeAlbumCovers=memo(function HomeAlbumCovers({albums,open}:{albums:Album[];open:React.RefObject<(album:Album)=>void>}){
  return <>{albums.map(a=><button key={a.id} onClick={()=>open.current(a)}><Artwork assetId={a.cover_id} label={a.title}/><strong title={a.title}>{a.title}</strong><small title={display(a.artists)}>{display(a.artists)}</small></button>)}</>;
});
export default function HomeMixes({api,playback,direct,reload,openTrack,openAlbum,browseTaste,editMix,similar}:{api:Api;playback:PlaybackClient;direct:boolean;reload:number;openTrack:(track:Track)=>void;openAlbum:(album:Album)=>void;browseTaste:(taste:Taste)=>void;editMix:()=>void;similar:(track:Pick<Track,'id'|'metadata'>)=>void}){
  const [taste,setTaste]=useState<Taste>('new-unheard'),[tracks,setTracks]=useState<Track[]>([]),[albums,setAlbums]=useState<Album[]>([]);
  const [total,setTotal]=useState(0),[loading,setLoading]=useState(true),[listError,setListError]=useState('');
  const [busy,setBusy]=useState(''),[error,setError]=useState(''),[message,setMessage]=useState('');
  const [picker,setPicker]=useState(false),[years,setYears]=useState<number[]|null>(null),[yearError,setYearError]=useState('');
  const lock=useRef(false),pickerRef=useRef<HTMLDialogElement>(null),albumRow=useRef<HTMLDivElement>(null);
  const openAlbumRef=useRef(openAlbum);openAlbumRef.current=openAlbum;
  const isAlbums=taste.endsWith('albums');
  useEffect(()=>{const abort=new AbortController();setLoading(true);setListError('');setTracks([]);setAlbums([]);setTotal(0);
    const request=isAlbums?api<{items:Album[];total:number}>('/browse/albums?'+new URLSearchParams({sort:'rating',descending:'true',limit:'30',...albumTaste(taste)}),'GET',undefined,{signal:abort.signal}):
      api<{items:Track[];total:number}>('/catalog/query','POST',{rule:tasteRule(taste),sort_by:tasteSort(taste),descending:true,limit:6,include_unavailable:false},{signal:abort.signal});
    void request.then(r=>{if(!abort.signal.aborted){setTotal(r.total);if(isAlbums)setAlbums(r.items as Album[]);else setTracks(r.items as Track[]);}}).catch(e=>{if(!abort.signal.aborted)setListError(e.message);}).finally(()=>{if(!abort.signal.aborted)setLoading(false);});
    return()=>abort.abort();
  },[api,taste,reload]);
  useEffect(()=>{
    const row=albumRow.current;if(!row)return;
    return installHomeAlbumScroll(row);
  },[taste,loading,albums.length]);
  useEffect(()=>{if(!picker)return;const dialog=pickerRef.current;dialog?.showModal();return()=>dialog?.close();},[picker]);
  useEffect(()=>{if(!picker)return;const abort=new AbortController();setYears(null);setYearError('');
    void api<{years:number[]}>('/browse/album-facets?years_only=true','GET',undefined,{signal:abort.signal}).then(r=>{if(!abort.signal.aborted)setYears(decades(r.years));}).catch(e=>{if(!abort.signal.aborted)setYearError(e.message);});return()=>abort.abort();
  },[api,picker]);
  async function mix(label:string,load:()=>Promise<Track[]>,albumOrder=false){
    if(lock.current)return;lock.current=true;setBusy(label);setError('');setMessage('');
    try{const items=await load();if(albumOrder){if(playback.state?.shuffled)await playback.act('shuffle',{shuffled:false});await playback.replace({asset_ids:items.map(t=>t.id)});}else await playback.random({asset_ids:items.map(t=>t.id)});
      setMessage(`${label} · ${items.length}곡 재생`);setPicker(false);
    }catch(e){setError(e instanceof Error?e.message:'믹스를 불러오지 못했습니다.');}finally{lock.current=false;setBusy('');}
  }
  const disabled=!!busy||playback.busy;
  const current=playback.state?.current?.track;
  return <section className="home-mixes" aria-label="믹스와 좋아하는 음악">
    {!direct&&current?.available&&<button className="home-similar" disabled={disabled} onClick={()=>similar(current)}><Radio size={20}/><span><strong>이 곡과 비슷한 음악</strong><small>{display(current.metadata.title)} · {display(current.metadata.artist)}</small></span><ChevronRight size={18}/></button>}
    <details className="home-extra-mixes"><summary>믹스·연대별로 듣기</summary><div className="section-caption"><h2>믹스</h2>{!direct&&<button onClick={editMix}><SlidersHorizontal size={15}/>믹스 설정<ChevronRight size={15}/></button>}</div>
    <div className="home-mix-cards">
      <button className="home-mix-card track-mix" disabled={disabled} onClick={()=>void mix('트랙 믹스',()=>homeTrackMix(api,direct))}><span className="mix-icon"><Music2/></span><span><strong>트랙 믹스</strong><small>곡을 섞어서 · 30곡</small></span><Play size={19} fill="currentColor"/></button>
      <button className="home-mix-card album-mix" disabled={disabled} onClick={()=>void mix('앨범 믹스',()=>homeAlbumMix(api),true)}><span className="mix-icon"><Disc3/></span><span><strong>앨범 믹스</strong><small>앨범을 섞어서 · 수록곡 순서대로</small></span><Play size={19} fill="currentColor"/></button>
      <button className="home-mix-card decade-mix" disabled={disabled} onClick={()=>setPicker(true)}><span className="mix-icon"><CalendarDays/></span><span><strong>연대 믹스</strong><small>라이브러리의 연대 선택</small></span><ChevronRight size={20}/></button>
    </div>
    </details>
    <div className="home-mix-status" aria-live="polite">{busy?`${busy} 불러오는 중…`:message}{error&&<span role="alert" className="notice error">{error}</span>}</div>
    <div className="home-taste-heading"><div className="home-taste-tabs" role="tablist" aria-label="좋아하는 음악">{tabs.map(tab=><button key={tab.key} role="tab" aria-selected={taste===tab.key} aria-controls="home-taste-panel" id={`home-tab-${tab.key}`} onClick={()=>setTaste(tab.key)}>{tab.key==='new-unheard'?<CalendarDays size={16}/>:tab.key==='rediscover'?<History size={16}/>:tab.key.startsWith('favorite')?<Heart size={16}/>:<Star size={16}/>}<span>{tab.label}</span></button>)}</div>
      <div className="home-taste-actions"><button disabled={disabled||loading||total===0} aria-label={`${tabs.find(t=>t.key===taste)!.label} 믹스 재생`} onClick={()=>void mix(tabs.find(t=>t.key===taste)!.label,isAlbums?()=>homeAlbumMix(api,albumTaste(taste)):()=>homeTrackMix(api,direct,tasteRule(taste)),isAlbums)}><Play size={15}/>믹스</button><button onClick={()=>browseTaste(taste)}>모두 보기<ChevronRight size={15}/></button></div>
    </div>
    <div className="home-taste-panel" id="home-taste-panel" role="tabpanel" aria-labelledby={`home-tab-${taste}`} aria-busy={loading}>
      {taste==='new-unheard'&&<p className="small muted">최근 30일에 추가했고 아직 재생하지 않은 곡</p>}{taste==='rediscover'&&<p className="small muted">좋아요 중 90일 동안 듣지 않았거나 재생 기록이 없는 곡</p>}
      {loading?<p className="home-taste-empty">불러오는 중…</p>:listError?<p className="notice error" role="alert">{listError}</p>:total===0?<p className="home-taste-empty">{taste==='new-unheard'?'최근 추가한 미청취 곡이 없습니다.':taste==='rediscover'?'오래 듣지 않은 좋아요 곡이 없습니다.':taste.startsWith('favorite')?'좋아요를 누른 음악이 여기에 표시됩니다.':'별점 4점 이상인 음악이 여기에 표시됩니다.'}</p>:isAlbums?<div key={taste} ref={albumRow} className="home-taste-albums" role="region" tabIndex={0} aria-label={`${tabs.find(t=>t.key===taste)!.label} 가로 목록`}><HomeAlbumCovers albums={albums} open={openAlbumRef}/></div>:<div className="home-taste-tracks">{tracks.map(t=><button key={t.id} disabled={disabled} onClick={()=>openTrack(t)} aria-label={`${display(t.metadata.title)} 재생`}><Artwork assetId={String(t.metadata.cover_id||t.id)}/><span><strong>{display(t.metadata.title)}</strong><small>{display(t.metadata.artist)}{taste==='rated'?` · ${t.metadata.rating}점`:''}</small></span><small>{duration(t.metadata.duration)}</small><Play size={15}/></button>)}</div>}
    </div>
    {picker&&<dialog ref={pickerRef} className="home-decade-dialog" aria-labelledby="home-decade-title" onCancel={()=>setPicker(false)} onClick={e=>{if(e.target===e.currentTarget)setPicker(false);}}><div className="section-caption"><h2 id="home-decade-title">연대 믹스</h2><button aria-label="연대 선택 닫기" onClick={()=>setPicker(false)}><X size={20}/></button></div>
      {yearError?<p role="alert" className="notice error">{yearError}</p>:years===null?<p>연대를 불러오는 중…</p>:!years.length?<p>발매 연도가 등록된 음악이 없습니다.</p>:<div className="home-decades">{years.map(year=><button key={year} disabled={disabled} onClick={()=>void mix(`${year}년대 믹스`,()=>homeTrackMix(api,direct,decadeRule(year)))}><CalendarDays size={19}/>{year}년대<Play size={15}/></button>)}</div>}{busy&&<p role="status">믹스 불러오는 중…</p>}{error&&<p className="notice error" role="alert">{error}</p>}
    </dialog>}
  </section>;
}
