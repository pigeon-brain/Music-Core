import {createRoot} from 'react-dom/client';
import OfflinePlaylistEditor from '../src/OfflinePlaylistEditor';
import type {Definition,Draft,Document} from '../src/offlinePlaylist';
import '../src/style.css';

const mode=new URLSearchParams(location.search).get('mode');
const original:Definition={
  name:'기존 기기 목록',kind:'SMART',entries:[],rule:{kind:'condition',field:'rating',op:'gte',value:3.5},
  sort_by:'artist',limit:23,version:8,
};
const existing:Document={id:'existing-doc',plan_id:'existing-plan',version:12,status:'clean',
  draft:structuredClone(original),base:structuredClone(original),items:[]};
const calls:Record<string,unknown>[]=[];
const created:Draft[]=[];
Object.assign(window,{offlineStarterFixture:{calls,created,existing}});
window.MusicCoreNativeBridge={
  onmessage:null,
  postMessage(message){
    const request=JSON.parse(message);
    if(request.action!=='offline')throw Error('Unexpected native bridge endpoint');
    const body=request.body;
    calls.push(structuredClone(body));
    let result:unknown;
    switch(body.action){
      case 'playlist-open':
        if(body.plan_id!==existing.plan_id)throw Error('Unexpected existing plan');
        result=existing;
        break;
      case 'playlist-create':
        created.push(structuredClone(body.draft));
        result={id:'new-doc',plan_id:'new-plan',version:1,status:'pending',draft:body.draft,
          base:{...body.draft,version:0},items:[]};
        break;
      case 'playlist-catalog':
        result=[];
        break;
      default:
        throw Error('Unexpected offline bridge action');
    }
    queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:request.id,result})}));
  },
};
createRoot(document.getElementById('root')!).render(
  <main><OfflinePlaylistEditor planId={mode==='existing'?existing.plan_id:null}
    newKind={mode==='static'?'STATIC':'SMART'} close={()=>{}}/></main>,
);
