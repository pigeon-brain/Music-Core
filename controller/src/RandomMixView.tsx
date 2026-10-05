import {useCallback,useEffect,useMemo,useRef,useState} from 'react';
import {Play,Plus,Search,Shuffle,X} from 'lucide-react';
import type {Api,QueueSource} from './playback/types';
import type {PlaybackClient} from './playback/usePlayback';
import {condition,display,type Rule,type Track} from './types';
import {homeTrackMix} from './homeMix';
import AlbumBrowser,{type Album} from './AlbumBrowser';
import TitleExclusions from './TitleExclusions';
import RuleEditor from './RuleEditor';
import {ruleError} from './ruleValidation';
import {rulePredicate} from './api/localRules';
import './mixPage.css';

type Browse={query:string;sort:string;offset:number;seed?:string;filters?:Record<string,string>};
type Collection={id:string;name:string;revision:string;total:number;offset:number;unavailable_count:number;items:Track[]};
const maximum=5000;

/** Read on action/preview only; preserve the server's CD/track order. */
export async function randomAlbumCollection(api:Api,id:string,rule:Rule|null,signal?:AbortSignal):Promise<Collection> {
  const path=`/browse/collections/album/${encodeURIComponent(id)}`;
  const first=await api<Collection>(`${path}?offset=0&limit=100`,'GET',undefined,{signal});
  if(first.total>maximum)throw Error('한 번에 최대 5,000곡까지 재생할 수 있습니다.');
  const rows=[...first.items];
  while(rows.length<first.total){
    const next=await api<Collection>(`${path}?offset=${rows.length}&limit=100`,'GET',undefined,{signal});
    if(next.revision!==first.revision||next.total!==first.total||next.offset!==rows.length||!next.items.length)throw Error('앨범의 곡이 변경됐습니다. 다시 시도하세요.');
    rows.push(...next.items);
  }
  const matches=rulePredicate(rule),items=rows.filter(track=>track.available&&matches(track));
  return {...first,offset:0,total:items.length,items};
}

export function randomAlbumPlayback(playback:PlaybackClient,load:(id:string)=>Promise<Collection>,filterAssets:(ids:string[])=>Promise<string[]>):PlaybackClient {
  async function resolve(source:QueueSource):Promise<QueueSource>{
    if('asset_ids' in source){const ids=await filterAssets(source.asset_ids);if(!ids.length)throw Error('조건에 맞는 재생 가능한 곡이 없습니다.');return {asset_ids:ids};}
    if(!('collection' in source)||source.collection.kind!=='album')return source;
    const collection=await load(source.collection.id);
    if(collection.revision!==source.collection.expected_revision)throw Error('앨범의 곡이 변경됐습니다. 다시 시도하세요.');
    if(!collection.items.length)throw Error('조건에 맞는 재생 가능한 곡이 없습니다.');
    return {asset_ids:collection.items.map(track=>track.id)};
  }
  return {...playback,replace:async(source,start=0)=>playback.replace(await resolve(source),start),
    act:async(action,values={})=>playback.act(action,values.source?{...values,source:await resolve(values.source)}:values)};
}

export default function RandomMixView({api,playback,direct,browse,changed,reload,ready,open,smart}:{
  api:Api;playback:PlaybackClient;direct:boolean;browse:Browse;changed:(value:Browse)=>void;reload:number;ready:()=>void;
  open:(album:Album,rule?:Rule|null)=>void;smart:()=>void;
}) {
  const [unit,setUnit]=useState<'track'|'album'>('album'),[trackCount,setTrackCount]=useState(30);
  const [rules,setRules]=useState<Rule[]>([]),[exclusions,setExclusions]=useState<Rule|null>(null),[showExclusions,setShowExclusions]=useState(false);
  const [items,setItems]=useState<Track[]|null>(null),[loading,setLoading]=useState(false),[busy,setBusy]=useState(false),[error,setError]=useState(''),[message,setMessage]=useState(''),[visible,setVisible]=useState(100);
  const [albums,setAlbums]=useState<{items:Album[];loading:boolean}>({items:[],loading:true});
  const onAlbums=useCallback((items:Album[],loading:boolean)=>setAlbums({items,loading}),[]);
  const rule=useMemo<Rule|null>(()=>{const children=[...rules,...(exclusions?[exclusions]:[])];return children.length>1?{kind:'all',children}:children[0]||null;},[rules,exclusions]);
  const invalid=rule?ruleError(rule):'',countValid=Number.isInteger(trackCount)&&trackCount>=1&&trackCount<=500;
  const loadAlbum=useCallback((id:string)=>{if(invalid)throw Error(invalid);return randomAlbumCollection(api,id,rule,AbortSignal.timeout(15000));},[api,rule,invalid]);
  const filterAssets=useCallback(async(ids:string[])=>{if(invalid)throw Error(invalid);const result=await api<{items:Track[]}>('/catalog/query','POST',{asset_ids:ids,rule,include_unavailable:false,limit:maximum});const permitted=new Set(result.items.filter(track=>track.available).map(track=>track.id));return ids.filter(id=>permitted.has(id));},[api,rule,invalid]);
  const albumPlayback=useMemo(()=>rule?{...randomAlbumPlayback(playback,loadAlbum,filterAssets),busy:playback.busy||!!invalid}:playback,[playback,loadAlbum,filterAssets,rule,invalid]);
  const previewApi=useCallback(async<T,>(path:string,method='GET',body?:unknown,options?:{signal?:AbortSignal}):Promise<T>=>{
    if(rule&&path.startsWith('/browse/collections/album/')){
      if(invalid)throw Error(invalid);
      const [pathname,query]=path.split('?'),params=new URLSearchParams(query),id=decodeURIComponent(pathname.split('/').at(-1)!);
      const collection=await randomAlbumCollection(api,id,rule,options?.signal),offset=Number(params.get('offset'))||0,limit=Number(params.get('limit'))||100;
      return {...collection,offset,items:collection.items.slice(offset,offset+limit)} as T;
    }
    return api<T>(path,method,body,options);
  },[api,rule,invalid]);
  const previousQuery=useRef(browse.query);
  useEffect(()=>{
    if(unit!=='track')return;
    setItems(null);setError('');setMessage('');setVisible(100);
    if(invalid||!countValid){setLoading(false);return;}
    const abort=new AbortController(),delay=previousQuery.current===browse.query?0:180;
    previousQuery.current=browse.query;setLoading(true);
    const searchRule:Rule|null=browse.query.trim()?{kind:'any',children:['title','artist','album'].map(field=>({kind:'condition',field,op:'contains',value:browse.query.trim()}))}:null;
    const combined=rule&&searchRule?{kind:'all' as const,children:[rule,searchRule]}:rule||searchRule;
    const timer=setTimeout(()=>{
      const cancellableApi:Api=(path,method,body)=>api(path,method,body,{signal:abort.signal});
      void homeTrackMix(cancellableApi,direct,combined||undefined,trackCount)
        .then(rows=>{if(!abort.signal.aborted)setItems(rows);})
        .catch(cause=>{if(!abort.signal.aborted)setError(cause instanceof Error?cause.message:'곡을 불러오지 못했습니다.');})
        .finally(()=>{if(!abort.signal.aborted){setLoading(false);ready();}});
    },delay);
    return()=>{abort.abort();clearTimeout(timer);};
  },[api,direct,unit,rule,invalid,trackCount,countValid,browse.query,browse.seed,reload,ready]);
  async function run(work:()=>Promise<void>){setBusy(true);setError('');setMessage('');try{await work();}catch(cause){setError(cause instanceof Error?cause.message:'재생할 수 없습니다.');}finally{setBusy(false);}}
  async function listTracks(){
    if(unit==='track')return items||[];
    const groups:Track[][]=[];
    for(let offset=0;offset<albums.items.length;offset+=3){
      groups.push(...await Promise.all(albums.items.slice(offset,offset+3).map(album=>loadAlbum(album.id).then(collection=>collection.items))));
      if(groups.reduce((total,rows)=>total+rows.length,0)>maximum)throw Error('현재 앨범 목록은 5,000곡을 넘습니다. 표시 개수를 줄이거나 앨범을 선택하세요.');
    }
    return [...new Map(groups.flat().map(track=>[track.id,track])).values()];
  }
  const disabled=busy||playback.busy||!!invalid||(unit==='album'?albums.loading||!albums.items.length:loading||!items?.length||!countValid);
  const controls=<>
    <select aria-label="랜덤 믹스 단위" value={unit} onChange={event=>{setUnit(event.target.value as typeof unit);setError('');setMessage('');}}><option value="album">앨범 단위</option><option value="track">곡 단위</option></select>
    <button disabled={busy||loading} onClick={()=>changed({...browse,sort:'random',seed:crypto.randomUUID(),offset:0})}><Shuffle size={16}/>다시 섞기</button>
    <button className="primary" disabled={disabled} title="현재 목록 재생" onClick={()=>void run(async()=>{const tracks=await listTracks();if(!tracks.length)throw Error('조건에 맞는 재생 가능한 곡이 없습니다.');if(playback.state?.shuffled)await playback.act('shuffle',{shuffled:false});await playback.replace({asset_ids:tracks.map(track=>track.id)});setMessage('목록 순서로 재생합니다.');})}><Play size={16}/>목록 재생</button>
    <button disabled={disabled} title="현재 목록을 큐에 추가" onClick={()=>void run(async()=>{const tracks=await listTracks();if(!tracks.length)throw Error('조건에 맞는 재생 가능한 곡이 없습니다.');await playback.act('append',{source:{asset_ids:tracks.map(track=>track.id)}});setMessage('큐에 추가했습니다.');})}><Plus size={16}/>큐에 추가</button>
  </>;
  const settings=<details className="random-mix-settings"><summary>상세설정{rule?' · 조건 적용 중':''}</summary>
    {unit==='track'&&<label className="random-track-count">고를 곡 수<input aria-label="랜덤 곡 수" type="number" min={1} max={500} value={trackCount} onChange={event=>setTrackCount(Number(event.target.value))}/></label>}
    <div className="rule-actions"><button onClick={()=>setRules(rows=>[...rows,condition()])}><Plus size={14}/>조건 추가</button><button onClick={()=>setRules(rows=>[...rows,{kind:'any',children:[condition()]}])}><Plus size={14}/>조건 그룹 추가</button>
      {!showExclusions&&<button onClick={()=>setShowExclusions(true)}><Plus size={14}/>제목 제외 추가</button>}</div>
    {rules.map((child,index)=><div className="random-mix-condition" key={index}><RuleEditor rule={child} onChange={next=>setRules(rows=>rows.map((row,i)=>i===index?next:row))}/><button className="icon-button" aria-label={`${index+1}번 조건 삭제`} onClick={()=>setRules(rows=>rows.filter((_,i)=>i!==index))}><X size={15}/></button></div>)}
    {showExclusions&&<><TitleExclusions rule={exclusions} onChange={setExclusions}/><button onClick={()=>{setExclusions(null);setShowExclusions(false);}}>제목 제외 삭제</button></>}
    {rule&&<p className="small muted">조건은 재생할 곡에 적용됩니다. 앨범 검색과 필터는 위 목록에서 선택하세요.</p>}
    {!countValid&&unit==='track'&&<p role="alert">곡 수는 1~500개로 입력하세요.</p>}
  </details>;
  const notices=<>{invalid&&<p role="alert">{invalid}</p>}{busy&&<p role="status">곡을 준비하는 중…</p>}{error&&<p role="alert" className="notice error">{error}</p>}{message&&<p role="status">{message}</p>}</>;
  return <section className="random-mix">
    {unit==='album'?<AlbumBrowser api={api} playback={albumPlayback} browse={{...browse,sort:'random'}} changed={changed} reload={reload} ready={ready} random open={album=>open(album,rule)} smart={smart}
      toolbarContent={controls} beforeResults={<>{settings}{notices}</>} onAlbums={onAlbums} previewApi={previewApi}/>:<>
      <div className="browse-toolbar random-track-toolbar"><div className="search"><Search size={18}/><input aria-label="곡 검색" placeholder="곡, 아티스트, 앨범 검색" value={browse.query} onChange={event=>changed({...browse,query:event.target.value,offset:0})}/></div>{controls}</div>
      {settings}{notices}{loading&&<p role="status">곡을 불러오는 중…</p>}
      {items&&<section aria-label="랜덤 곡 목록"><p className="count">{items.length}곡</p><ol className="random-mix-results">{items.slice(0,visible).map(track=><li key={track.id}><strong>{display(track.metadata.title)}</strong><small>{display(track.metadata.artist)} · {display(track.metadata.album)}</small></li>)}</ol>
        {items.length>visible&&<button onClick={()=>setVisible(value=>value+100)}>다음 {Math.min(100,items.length-visible)}곡 보기</button>}</section>}
    </>}
  </section>;
}
