import {createRoot} from 'react-dom/client';
import PlayerOfflineView from '../src/PlayerOfflineView';
import type {Api} from '../src/playback/types';
import type {PlaybackClient} from '../src/playback/usePlayback';
import '../src/style.css';
const state:any={plans:[{id:'kept',name:'기존 보관 음악',updated:1,trackIds:['one'],bytes:1024}],used_bytes:1024,max_bytes:512*1024**2,pending:0,pending_save:{id:'pending-one',name:'퇴근길에 듣는 음악',done:2,total:5,error:'연결이 끊겨 다운로드를 중단했습니다.'}};
if(new URLSearchParams(location.search).has('auth'))state.pending_save={...state.pending_save,status:'auth_required',error:'로그인 확인이 필요합니다.'};
const calls:any[]=[];Object.assign(window,{pendingCalls:calls});
const notify=()=>window.dispatchEvent(new Event('music-core-offline-changed'));
const api:Api=async<T,>(_path,method,body,options)=>{
 if(method==='POST'){
  const request=body as {action:string;id:string};calls.push(request);
  if(request.id!==state.pending_save?.id)throw Error('보관 작업이 변경됐습니다.');
  if(request.action==='retry-save'){
   state.pending_save.error=null;state.pending_save.status='pending';notify();
   await new Promise<void>((resolve,reject)=>{const timer=setTimeout(resolve,700);options?.signal?.addEventListener('abort',()=>{clearTimeout(timer);state.pending_save.error='다운로드를 일시 중단했습니다.';notify();reject(new DOMException('Stopped','AbortError'));},{once:true});});
   state.plans.push({id:'new',name:state.pending_save.name,updated:2,trackIds:['one','two','three','four','five'],bytes:5000});state.pending_save=null;
  }else if(request.action==='discard-save'){state.pending_save=null;}
 }
 return structuredClone(state) as T;
};
createRoot(document.getElementById('root')!).render(<main style={{padding:16}}><PlayerOfflineView api={api} playback={{} as PlaybackClient}/></main>);
