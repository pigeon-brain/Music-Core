import {createRoot} from 'react-dom/client';import TrackRetention from '../src/TrackRetention';import {SubsonicProvider} from '../src/api/musicProvider';import {createDirectApi} from '../src/api/directApi';import type {Api} from '../src/playback/types';import '../src/style.css';
const calls:unknown[]=[];Object.assign(window,{retentionCalls:calls});const params=new URLSearchParams(location.search);
const result={asset_id:'track',truncated:false,files:[{stored_bytes:10485760,state:'complete',owners:[{plan_id:'one',name:'산책할 때 듣는 곡',mode:'manual'},{plan_id:'two',name:'주말 자동 갱신 목록',mode:'automatic'}],reasons:['shared_plans','current_queue']}]};
const fixtureApi:Api=async(_path,method,body)=>{calls.push({method,body});if(params.has('error'))throw Error('synthetic private detail');return (method==='POST'?result:{capabilities:{offline_track_retention:!params.has('legacy')}}) as never;};
let api=fixtureApi;
if(params.has('real')){
 const provider=new SubsonicProvider(crypto.randomUUID(),async(_endpoint,values)=>({data:{song:{id:values?.id,title:'검증용 저장곡',size:3}},total:1}));
 const direct=createDirectApi(provider),original=window.fetch.bind(window);
 window.fetch=async(input,init)=>String(input).includes('/subsonic-stream?')?new Response(new Uint8Array([1,2,3])):original(input,init);
 await direct('/player/offline','POST',{action:'save',name:'실제 저장 목록 A',source:{asset_ids:['track']}});
 await direct('/player/offline','POST',{action:'save',name:'실제 저장 목록 B',source:{asset_ids:['track']}});
 api=async(path,method,body,options)=>{calls.push({method,body});return direct(path,method,body,options);};
}
createRoot(document.getElementById('root')!).render(<main style={{padding:20,maxWidth:500}}><h2>곡 정보</h2><TrackRetention api={api} assetId="track"/></main>);
