import {useState} from 'react';import {createRoot} from 'react-dom/client';import RecommendationHistory from '../src/RecommendationHistory';import type {Api} from '../src/playback/types';import {createCoreApi} from '../src/api/client';import '../src/style.css';
const calls:string[]=[];Object.assign(window,{historyCalls:calls,historyFail:false});
const api:Api=async(path)=>{calls.push(path);if((window as unknown as {historyFail:boolean}).historyFail)throw Error('private-provider-detail');
 if(path==='/catalog/query')return {items:[{id:'song',available:true,metadata:{title:'긴 제목의 추천 곡 · A very long musical movement and another subtitle',artist:'예시 아티스트'}}]} as never;
 return {history_limit:100,repeat_exclusion_limit:1000,entries:[{entry_id:'first',asset_id:'song',method:'sonic',added_at:'2026-01-01T00:01:00Z'},{entry_id:'second',asset_id:'song',method:'metadata',added_at:'2026-01-01T00:00:00Z'}]} as never;};
const params=new URLSearchParams(location.search);
const realApi=createCoreApi({token:()=>sessionStorage.getItem('test-recommendation-history-token')??''});
function App(){const [session,setSession]=useState(params.get('session')??'one');return <main style={{padding:20,maxWidth:600}}><h2>믹스·라디오</h2><button onClick={()=>setSession('two')}>다른 세션</button><RecommendationHistory key={session} api={params.has('live')?realApi:api} sessionId={session}/></main>;}
createRoot(document.getElementById('root')!).render(<App/>);
