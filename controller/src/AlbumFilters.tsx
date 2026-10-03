import {useEffect,useState} from 'react';
import {SlidersHorizontal,X} from 'lucide-react';
import type {Api} from './playback/types';
type Facets={supported?:string[];artists:{id:string;name:string}[];genres:string[];years:number[];formats:string[];libraries:{id:string;name:string}[]};
const labels:Record<string,string>={artist_id:'아티스트',genre:'장르',year:'발매 연도',library_id:'저장소',format:'파일 형식',favorite:'좋아요',min_rating:'별점'};
export default function AlbumFilters({api,values,change,reload}:{api:Api;values:Record<string,string>;change:(v:Record<string,string>)=>void;reload:number}) {
  const [facets,setFacets]=useState<Facets|null>(null),[error,setError]=useState(''),[requested,setRequested]=useState(false);
  const needed=requested||Object.keys(values).length>0;
  useEffect(()=>{if(!needed)return;const abort=new AbortController();setError('');void api<Facets>('/browse/album-facets','GET',undefined,{signal:abort.signal}).then(v=>{if(!abort.signal.aborted)setFacets(v);}).catch(e=>{if(!abort.signal.aborted)setError(e.message);});return()=>abort.abort();},[api,reload,needed]);
  const remove=(key:string)=>{const next={...values};delete next[key];change(next);};
  const options=(key:string):{value:string;label:string}[]=>{
    if(key==='artist_id')return facets?.artists.map(v=>({value:v.id,label:v.name}))||[];
    if(key==='library_id')return facets?.libraries.map(v=>({value:v.id,label:v.name}))||[];
    if(key==='favorite')return [{value:'true',label:'좋아요 앨범'},{value:'false',label:'좋아요 하지 않은 앨범'}];
    if(key==='min_rating')return Array.from({length:10},(_,i)=>({value:String((i+1)/2),label:`${(i+1)/2}점 이상`}));
    return (facets?.[key==='genre'?'genres':key==='year'?'years':'formats']||[]).map(v=>({value:String(v),label:String(v)}));
  };
  return <div className="album-filters">
    <label className="album-filter-add"><SlidersHorizontal size={16}/><select aria-label="필터 추가" value="" onFocus={()=>setRequested(true)} onChange={e=>{if(e.target.value){setRequested(true);change({...values,[e.target.value]:''});}}}><option value="">필터 추가</option>{Object.entries(labels).filter(([key])=>!(key in values)&&(!facets?.supported||facets.supported.includes(key))).map(([key,label])=><option key={key} value={key}>{label}</option>)}</select></label>
    {Object.entries(values).map(([key,value])=><div className="album-filter" key={key}><label><span>{labels[key]}</span><select aria-label={`${labels[key]} 필터`} value={value} onChange={e=>change({...values,[key]:e.target.value})}><option value="">전체</option>{options(key).map(v=><option value={v.value} key={v.value}>{v.label}</option>)}</select></label><button className="icon-button" aria-label={`${labels[key]} 필터 제거`} onClick={()=>remove(key)}><X size={15}/></button></div>)}
    {Object.keys(values).length>0&&<button className="filter-clear" onClick={()=>change({})}>필터 초기화</button>}
    {error&&<p className="notice error" role="alert">{error}</p>}
  </div>;
}
