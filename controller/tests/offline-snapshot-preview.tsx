import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import OfflineView from '../src/OfflineView';
import '../src/style.css';
let chosen='';
window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){const c=JSON.parse(raw);let result:unknown;
  if(c.action==='offline'&&c.body.action==='state')result={plans:[
    {id:'refresh',name:'갱신 예제',status:'updating',count:5,downloaded:0,playable_count:3,playback_count:3,updating_snapshot:true,bytes:1000,automatic:true,unavailable:0},
    {id:'missing',name:'파일 누락 예제',status:'ready',count:2,downloaded:0,missing_files:2,playable_count:0,playback_count:2,bytes:1000,automatic:true,unavailable:0}],
    used_bytes:1000,max_bytes:2147483648,cached_tracks:3,wifi_only:true,outbox:[]};
  else if(c.action==='offline'&&c.body.action==='tracks')result=[0,1,2].map(i=>({id:`track-${i}`,sha256:'old',offline_media_id:`occurrence-${i}`,metadata:{title:`이전 저장곡 ${i+1}`,artist:['예제'],duration:100},preferences:{favorite:false,rating:0,version:1}}));
  else if(c.action==='offline-play'){chosen=JSON.stringify(c.body);result={accepted:true};}
  else throw new Error('Unexpected fixture action');
  queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:c.id,result})}));
}};
function Fixture(){const [result,setResult]=useState('');return <main className="offline-standalone" style={{width:390,maxWidth:'100%',margin:'auto',padding:10}}>
  <p>PC 검사 예제 · 실제 기기 재생 없음</p><button onClick={()=>setResult(chosen)}>선택 요청 확인</button><output>{result}</output><OfflineView/>
</main>;}
const root=createRoot(document.getElementById('root')!);root.render(<Fixture/>);
if(import.meta.hot)import.meta.hot.dispose(()=>root.unmount());
