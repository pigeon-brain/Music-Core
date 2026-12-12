import {createRoot} from 'react-dom/client';
import OfflineView from '../src/OfflineView';
import '../src/style.css';
const params=new URLSearchParams(location.search),paused=params.has('paused');
const state={capabilities:params.has('legacy')?{}:{offline_plan_retry:true},plans:[{id:'failed',name:'저녁 산책',status:params.has('auth')?'auth_required':'retry_wait',error:'연결을 확인해 주세요.',count:5,downloaded:2,bytes:20*1024**2,automatic:false,unavailable:0,retry_available:true},{id:'ready',name:'출근길',status:'ready',error:null,count:3,downloaded:3,bytes:30*1024**2,automatic:true,unavailable:0,retry_available:false}],used_bytes:50*1024**2,max_bytes:1024**3,wifi_only:true,waiting_for_unmetered:params.has('metered'),downloads_paused:paused,cached_tracks:5,outbox:[]};
const calls:unknown[]=[];Object.assign(window,{offlineRetryCalls:calls});
window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){const request=JSON.parse(raw);if(request.action==='offline'&&request.body.action==='retry-plan'){calls.push(request.body);state.plans[0].status='pending';state.plans[0].error=null;state.plans[0].retry_available=false;}
 queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:request.id,result:structuredClone(state)})}));
}};
createRoot(document.getElementById('root')!).render(<main style={{padding:16}}><OfflineView back={()=>{}}/></main>);
