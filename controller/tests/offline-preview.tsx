// UI fixture only. Not included in the production Vite entry or APK.
import React from 'react';
import {createRoot} from 'react-dom/client';
import OfflineView from '../src/OfflineView';
import '../src/style.css';
const track={id:'test-track',metadata:{title:'Blue Hour',artist:['Core Ensemble'],album:'Quiet Corners',codec:'flac',duration:211},preferences:{favorite:false,rating:3,version:1}};
const lyrics=new URLSearchParams(location.search).has('malformed-lyrics')?{}:{source:'embedded',synced:false,text:'저장된 가사',lines:[]};
const state={plans:[{id:'test-plan',name:'좋아하는 재즈',status:'ready',error:null,count:24,downloaded:24,bytes:819200000,automatic:true,unavailable:1}],
  used_bytes:819200000,max_bytes:2147483648,wifi_only:true,cached_tracks:24,
  outbox:[{id:'conflict',asset_id:'test-track',kind:'preferences',status:'conflict',error:'Core에서 별점이 변경됐습니다.'}],
  playback:{active:true,index:0,track,count:24,playing:false,position:52,repeat_mode:'off',shuffled:false}};
window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){const request=JSON.parse(raw);let result:unknown=state;const body=request.body;
  if(request.action==='offline-command') {if(body.action==='play'||body.action==='pause')state.playback.playing=body.action==='play';if(body.action==='shuffle')state.playback.shuffled=body.shuffled;if(body.action==='repeat')state.playback.repeat_mode=body.repeat_mode;}
  if(request.action==='offline') {
    if(body.action==='tracks') result=[track];
    if(body.action==='extras') result={artwork:{status:'empty'},lyrics:{status:'ready',value:lyrics}};
    if(body.action==='config') {state.max_bytes=body.max_bytes;state.wifi_only=body.wifi_only;}
    if(body.action==='resolve') state.outbox=[];
    if(body.action==='preferences')Object.assign(track.preferences,body.changes);
  }
  queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:request.id,result})}));
}};
createRoot(document.getElementById('root')!).render(<main className="offline-standalone"><p className="muted">PC 화면 검증용 예제 · 실제 다운로드·재생 없음</p><OfflineView back={()=>{}}/></main>);
