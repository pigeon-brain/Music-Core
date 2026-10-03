import {useState} from 'react';
import {Heart,Star} from 'lucide-react';
import type {Api} from './playback/types';
import './inlinePreferences.css';
export type InlinePreference={favorite:boolean;rating:number;version?:number};
export default function InlinePreferences({api,path,value,changed,label,alwaysVisible=false}:{api:Api;path:string;value:InlinePreference;changed:(value:InlinePreference)=>void;label:string;alwaysVisible?:boolean}){
 const [busy,setBusy]=useState(false),[error,setError]=useState('');
 async function save(patch:(current:InlinePreference)=>Partial<InlinePreference>){
  if(busy)return;setBusy(true);setError('');
  try{
   const current=value.version===undefined?await api<InlinePreference>(path):value;
   changed(await api<InlinePreference>(path,'PATCH',{expected_version:current.version,...patch(current)}));
  }catch(e){setError(e instanceof Error?e.message:'저장 실패');try{changed(await api<InlinePreference>(path));}catch{}}
  finally{setBusy(false);}
 }
 return <div className={`inline-preferences${alwaysVisible?' is-visible':''}`} aria-label={`${label} 평가`}>
  <div className="inline-stars" role="group" aria-label={`별점 ${value.rating||0}점`}>
   {[1,2,3,4,5].map(n=><span key={n} className="inline-star"><Star className="star-outline" size={18} aria-hidden="true"/>
    <span className="inline-star-fill" style={{width:`${Math.max(0,Math.min(1,value.rating-n+1))*18}px`}}><Star size={18} fill="currentColor" aria-hidden="true"/></span>
    {[n-.5,n].map(score=><button key={score} aria-label={`${label} 별점 ${score}점`} aria-pressed={value.rating===score} title={`${score}점 · 다시 누르면 지우기`} disabled={busy} onClick={()=>void save(current=>({rating:current.rating===score?0:score}))}/>)}</span>)}
  </div>
  <button className={`inline-heart ${value.favorite?'is-favorite':''}`} aria-label={`${label} 좋아요`} aria-pressed={value.favorite} title="좋아요" disabled={busy} onClick={()=>void save(current=>({favorite:!current.favorite}))}><Heart size={18} fill={value.favorite?'currentColor':'none'}/></button>
  {error&&<span role="alert" className="inline-preference-error">{error}</span>}
 </div>;
}
