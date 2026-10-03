// UI fixture only: production Vite entry and APK do not include this file.
import React from 'react';
import {createRoot} from 'react-dom/client';
import OfflineView from '../src/OfflineView';
import {newDraft,type Document,type Draft,type Definition} from '../src/offlinePlaylist';
import '../src/style.css';

const copy=<T,>(v:T):T=>JSON.parse(JSON.stringify(v));
const key='music-core-smart-playlist-ui-fixture-v1';
const initial='00000000-0000-4000-8000-000000000001';
const definition={...newDraft('SMART'),name:'보관한 재즈',version:4,kind:'SMART'} as Definition;
definition.rule!.children![0].value='Jazz';
const docs:Record<string,Document>=JSON.parse(localStorage.getItem(key)??'null')??{[initial]:{plan_id:initial,id:initial,version:1,draft:definition,base:definition,status:'clean',items:[]}};
let active=initial;
const save=()=>localStorage.setItem(key,JSON.stringify(docs));
const snapshot=()=>({plans:Object.values(docs).map(d=>({id:d.plan_id,name:d.draft.name,kind:d.draft.kind??'STATIC',editable:true,draft_status:d.status,
  status:'ready',error:null,count:d.plan_id===initial?2:0,downloaded:d.plan_id===initial?2:0,bytes:0,automatic:true,unavailable:0})),
  used_bytes:0,max_bytes:2147483648,wifi_only:true,cached_tracks:2,outbox:[],playback:{active:false}});

window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){
  const request=JSON.parse(raw),body=request.body;
  try {
    if(request.action!=='offline')throw new Error('Unexpected fixture action');
    let result:unknown;
    const doc=docs[body.plan_id];
    switch(body.action) {
      case 'state':result=snapshot();break;
      case 'playlist-catalog':result=[];break;
      case 'playlist-open':active=body.plan_id;result=doc;break;
      case 'playlist-create':{
        const id=crypto.randomUUID();active=id;
        docs[id]={plan_id:id,id,version:1,draft:copy(body.draft),base:{...copy(body.draft),kind:body.draft.kind??'STATIC',version:0},status:'pending',items:[]};result=docs[id];break;
      }
      case 'playlist-save':
        if(body.version!==doc.version)throw new Error('기기 버전 충돌');
        doc.draft=copy(body.draft);doc.version++;if(doc.status!=='conflict')doc.status='pending';result=doc;break;
      case 'playlist-compare':result=doc;break;
      case 'playlist-resolve':
        if(doc.status!=='conflict'||doc.server?.version!==body.server_version||doc.version!==body.version)throw new Error('버전 충돌');
        if(body.choice==='server')doc.draft=copy(doc.server);
        doc.base=copy(doc.server);doc.version++;doc.status=body.choice==='server'?'clean':'pending';doc.error='';delete doc.server;result=doc;break;
      default:throw new Error('Unsupported fixture request: '+body.action);
    }
    save();const payload=JSON.stringify({id:request.id,result});queueMicrotask(()=>this.onmessage?.({data:payload}));
  } catch(error) {queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:request.id,error:String(error)})}));}
}};
function Preview() {
  return <main className="offline-standalone"><p>PC 화면 검사 예제 · 실제 Core/파일 전송 없음</p>
    <button onClick={()=>{const doc=docs[active];doc.status='conflict';doc.version++;doc.error='Core에서 규칙이 변경됐습니다.';
      doc.server={...copy(doc.draft),kind:doc.draft.kind??'STATIC',name:'Core의 다른 조건',limit:12,sort_by:'artist',version:doc.base.version+1};
      if(doc.server.rule)doc.server.rule.children![0].value='Rock';save();}}>서버 변경 예제</button>
    <OfflineView back={()=>{}}/></main>;
}
createRoot(document.getElementById('root')!).render(<Preview/>);
