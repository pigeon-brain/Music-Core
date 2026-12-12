import {createRoot} from 'react-dom/client';
import PlayerOfflineView from '../src/PlayerOfflineView';
import type {Api} from '../src/playback/types';
import type {PlaybackClient} from '../src/playback/usePlayback';
import '../src/style.css';
const M=1024**2;
const state={plans:[{id:'saved',name:'저녁에 듣는 음악',updated:1,trackIds:['one','two'],bytes:12*M}],used_bytes:12*M,max_bytes:512*M,pending:0,plan_storage:[{id:'saved',stored_bytes:12*M,shared_bytes:4*M,reclaimable_bytes:6*M}]};
const calls:unknown[]=[];let gets=0;
Object.assign(window,{storageCalls:calls,changeStoredPlan:()=>{state.plans[0].updated++;}});
const api:Api=async<T,>(_path,method,body)=>{
 if(method==='POST'){
  calls.push(body);
  const request=body as {expected_updated:number};
  if(request.expected_updated!==state.plans[0].updated)throw new Error('보관 목록이 변경됐습니다. 다시 확인해 주세요.');
  state.plans=[];
 }else if(++gets===2){state.plan_storage[0].reclaimable_bytes=5*M;}
 return structuredClone(state) as T;
};
createRoot(document.getElementById('root')!).render(<main style={{padding:16}}><PlayerOfflineView api={api} playback={{} as PlaybackClient}/></main>);
