import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import ArtistResolve from '../src/ArtistResolve';
import {runOverlayBackAction} from '../src/useBackAction';
import type {Api} from '../src/playback/types';
import '../src/style.css';
const longName='タイキシャトル(CV.大坪由佳)、グラスワンダー（CV.前田玲奈）、スペシャルウィーク(CV.和氣あず未)'.repeat(4);
const recording='11111111-1111-4111-8111-111111111111';
const result=(id:string)=>({token:'review-'+id,artist_id:id,tracks:3,unresolved:1,proposals:[{asset_id:'track-one',title:longName,expected_version:1,before:[{name:'元のまとめた名前',role:'primary'},{name:'元のアルバム名',role:'album'}],credits:[{name:'タイキシャトル(CV.大坪由佳)',role:'primary',musicbrainz_id:recording,source:'musicbrainz'},{name:'グラスワンダー（CV.前田玲奈）',role:'primary',musicbrainz_id:recording,source:'musicbrainz'}],evidence:{source_urls:[`https://musicbrainz.org/recording/${recording}`,'https://musicbrainz.org.evil.example/recording/bad','javascript:alert(1)','http://musicbrainz.org/recording/bad','https://evil.example','https://user@musicbrainz.org/recording/bad'],credit_scope:'recording'}}]});
const roleResult=(id:string)=>({...result(id),proposals:[
  {asset_id:'ado-remix',title:'Ado remix',expected_version:1,before:[{name:'Ado',role:'primary'},{name:'Jax Jones',role:'primary'},{name:'Existing album',role:'album'},{name:'Original featured artist',role:'featured'},{name:'Original composer',role:'composer'},{name:'Original lyricist',role:'lyricist'},{name:'Original conductor',role:'conductor'}],credits:[{name:'Ado',role:'primary'},{name:'Jax Jones',role:'remixer'},{name:'Verified composer',role:'composer'}],evidence:{source_urls:[`https://musicbrainz.org/recording/${recording}`,`https://musicbrainz.org/work/${recording}`],credit_scope:'recording'}},
  {asset_id:'cory-conductor',title:'Cory ensemble',expected_version:1,before:[{name:'Cory Henry',role:'primary'},{name:'Metropole Orkest',role:'primary'},{name:'Jules Buckley',role:'primary'}],credits:[{name:'Cory Henry',role:'primary'},{name:'Metropole Orkest',role:'primary'},{name:'Jules Buckley',role:'conductor'}],evidence:{source_urls:[`https://musicbrainz.org/recording/${recording}`],credit_scope:'recording'}}
]});
type Call={path:string;method:string;body:unknown;signal?:AbortSignal};
declare global{interface Window{artistResolveTest:{calls:Call[];mode:string;deferApply:boolean;resolveCheck?:()=>void;resolveApply?:()=>void;done:number;switchArtist:()=>void;back:()=>boolean}}}
window.artistResolveTest={calls:[],mode:'normal',deferApply:false,done:0,switchArtist:()=>{},back:runOverlayBackAction};
const api=(async(path,method='GET',body,options)=>{
  const state=window.artistResolveTest;state.calls.push({path,method,body,signal:options?.signal});
  if(path.endsWith('/apply')){
    if(state.deferApply)return await new Promise(resolve=>{state.resolveApply=()=>resolve({changed:1,unresolved:1});});
    return {changed:1,unresolved:1};
  }
  const preview=result(path.split('/')[3]);
  if(state.mode==='error')throw Error('참여 정보 확인 실패');
  if(state.mode==='empty')return {...preview,proposals:[],unresolved:3};
  if(state.mode==='roles')return roleResult(path.split('/')[3]);
  if(state.mode==='mismatch')return {...preview,proposals:preview.proposals.map(proposal=>({...proposal,evidence:{...proposal.evidence,local_title:proposal.title,local_album:'번역한 앨범',source_title:'External recording title',source_album:'External release title',title_matches:false,album_matches:false}}))};
  if(state.mode==='slow')return await new Promise(resolve=>{state.resolveCheck=()=>resolve(preview);});
  return preview;
}) as Api;
function Preview(){
  const [artist,setArtist]=useState({id:'one',name:longName}),[done,setDone]=useState(0);
  window.artistResolveTest.switchArtist=()=>setArtist(value=>value.id==='one'?{id:'two',name:'別のアーティスト'}:{id:'one',name:longName});
  return <main style={{padding:20,maxWidth:1000,margin:'auto'}}><h1 style={{overflowWrap:'anywhere'}}>{artist.name}</h1><ArtistResolve api={api} artist={artist} done={()=>{window.artistResolveTest.done++;setDone(value=>value+1);}}/><p>적용 완료 {done}회</p></main>;
}
createRoot(document.getElementById('preview')!).render(<Preview/>);
