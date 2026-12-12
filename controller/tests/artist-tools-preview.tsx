import React,{useState} from 'react';import {createRoot} from 'react-dom/client';
import ArtistNameRules from '../src/ArtistNameRules';
import {CoreApiError} from '../src/api/client';
import ArtistInfo from '../src/ArtistInfo';import ArtistSplit from '../src/ArtistSplit';import type {Api} from '../src/playback/types';import '../src/style.css';
const longName=['タイキシャトル(CV.大坪由佳)','グラスワンダー（CV.前田玲奈）','スペシャルウィーク(CV.和氣あず未)','サイレンススズカ(CV.高野麻里佳)','テイエムオペラオー(CV.徳井青空)'].join('、');
const first='11111111-1111-4111-8111-111111111111',second='22222222-2222-4222-8222-222222222222';
const detail=(id:string)=>({id,name:id==='one'?longName:'別のアーティスト',aliases:[],tracks:25,albums:4,duration:1000,cover_id:'',genres:['J-Pop'],years:[2020,2025],formats:['FLAC'],roles:{primary:25},collaborators:[{artist_id:'peer',name:longName.repeat(2),tracks:4}],info:null});
const candidateResult={candidates:[{id:first,name:'タイキシャトル',disambiguation:'架空キャラクター',type:'Character',country:'JP'},{id:second,name:'同名の別アーティスト',disambiguation:'別の人物',type:'Person',country:'US'}]};
declare global{interface Window{artistTools:{calls:{path:string;method:string;body:unknown;signal?:AbortSignal}[];splitRevision:string;deferSave:boolean;resolveSearch?:()=>void;resolveSave?:()=>void}}}
window.artistTools={calls:[],splitRevision:'one',deferSave:false};
let nameRules={literal_names:[] as string[],version:0};
const api=(async(path,method='GET',body,options)=>{
 window.artistTools.calls.push({path,method,body,signal:options?.signal});const id=path.split('/')[3];
 if(path.startsWith('/libraries/synthetic/artist-rules')){
  if(method==='GET')return nameRules;
  const change=body as {literal_names:string[];expected_version:number;preview_revision?:string};
  if(change.expected_version!==nameRules.version)throw Error('아티스트 정보가 변경됐습니다.');
  if(method==='POST')return {total:1,page_size:20,preview_revision:'name-rules-reviewed',items:[{
   id:'rule-track',title:'Synthetic rule track',before:[{name:'Synthetic A',role:'primary'},{name:'Synthetic B',role:'primary'}],
   after:change.literal_names.map(name=>({name,role:'primary'})),
  }]};
  if(change.preview_revision!=='name-rules-reviewed')throw Error('변경안을 먼저 확인해 주세요.');
  nameRules={literal_names:change.literal_names,version:nameRules.version+1};
  return {...nameRules,changed:1};
 }
 if(method==='POST'&&(path.endsWith('/split')||path.includes('/split-preview?'))&&
    (body as {expected_revision:string}).expected_revision!==window.artistTools.splitRevision){
  throw new CoreApiError('아티스트 정보가 변경됐습니다.',409);
 }
 if(path.includes('/split-preview?')){
  const offset=Number(new URLSearchParams(path.split('?')[1]).get('offset'));
  const {names}=body as {names:string[]};
  return {total:25,page_size:20,preview_revision:'reviewed',items:[{
   id:'sample-'+offset,title:'Synthetic track '+(offset+1),manual:false,
   before:[{name:longName,role:'primary'}],after:names.map(name=>({name,role:'primary'})),
  }]};
 }
 if(path.endsWith('/split'))return method==='POST'?{artists:[{id:'split',name:'タイキシャトル(CV.大坪由佳)'}]}:{tracks:25,names:[],revision:window.artistTools.splitRevision};
 if(path.endsWith('/info/search')){if((body as {query:string}).query==='error')throw Error('후보 검색 실패');if((body as {query:string}).query==='slow')return await new Promise(resolve=>{window.artistTools.resolveSearch=()=>resolve(candidateResult);});return candidateResult;}
 if(path.endsWith('/info')){const value={...detail(id),info:{musicbrainz_id:(body as {musicbrainz_id?:string}).musicbrainz_id||first,biography:'<b>Biography text</b><img src="bad" onerror="window.artInjected=true">',links:[]}};if(window.artistTools.deferSave)return await new Promise(resolve=>{window.artistTools.resolveSave=()=>resolve(value);});return value;}
 return detail(id);
}) as Api;
function Preview(){const [artist,setArtist]=useState({id:'one',name:longName});return <main style={{padding:20,maxWidth:1100,margin:'auto'}}><button onClick={()=>setArtist(artist.id==='one'?{id:'two',name:'別のアーティスト'}:{id:'one',name:longName})}>다른 아티스트</button><section className="page-heading artist-heading"><div><h1 title={artist.name}>{artist.name}</h1></div></section><div className="artist-view-switch"><button>앨범</button><button>참여 곡</button><ArtistSplit api={api} artist={artist} done={values=>setArtist(values[0] as {id:string;name:string})}/></div><ArtistInfo api={api} artist={artist} admin open={value=>setArtist(value as {id:string;name:string})} reload={0}/><ArtistNameRules api={api} id="synthetic"/></main>}
createRoot(document.getElementById('preview')!).render(<Preview/>);
