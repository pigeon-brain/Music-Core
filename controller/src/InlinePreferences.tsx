import {useState} from 'react';
import {Heart} from 'lucide-react';
import RatingStars from './RatingStars';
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
  <RatingStars value={value.rating} label={label} disabled={busy} change={score=>void save(current=>({rating:current.rating===score?0:score}))}/>
  <button className={`inline-heart ${value.favorite?'is-favorite':''}`} aria-label={`${label} 좋아요`} aria-pressed={value.favorite} title="좋아요" disabled={busy} onClick={()=>void save(current=>({favorite:!current.favorite}))}><Heart size={18} fill={value.favorite?'currentColor':'none'}/></button>
  {error&&<span role="alert" className="inline-preference-error">{error}</span>}
 </div>;
}
