import {CoreContinuity} from '../src/playback/coreContinuity';
import {BrowserEndpoint} from '../src/playback/BrowserEndpoint';
import type {Api,PlaybackState,ClaimResult} from '../src/playback/types';
const raw:Api=async(path,method='GET',body)=>{
  const response=await fetch('/tests/core'+path,{method,headers:{'Content-Type':'application/json'},...(body?{body:JSON.stringify(body)}:{})});
  if(!response.ok)throw Object.assign(Error('fixture '+response.status),{status:response.status});
  return response.json();
};
window.MusicCoreHost={request:async(action,body)=>{
  const value=body as {spec?:{sha256:string;bytes:number};sha256?:string};
  if(action==='core-media-download')return {sha256:value.spec!.sha256,bytes:value.spec!.bytes} as never;
  if(action==='core-media-ticket')return {url:'/tests/saved.wav?revision='+value.sha256} as never;
  throw Error(action);
}};
const continuity=new CoreContinuity(raw,'firefox-fixture','synthetic'),api=continuity.api;
const audio=new Audio();audio.muted=true;
let current:PlaybackState,errors:string[]=[];
const ingest=(value:PlaybackState)=>{current=value;endpoint.update(value);};
const endpoint=new BrowserEndpoint(audio,api,'fixture-browser',ingest,async()=>{},message=>errors.push(message),()=>{});
const control=(body:unknown)=>fetch('/tests/control',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
document.querySelector('#start')!.addEventListener('click',()=>void(async()=>{
 await api('/status');await api('/player/offline','POST',{action:'save',name:'synthetic',source:{asset_ids:[]}});
 const claim=await raw<ClaimResult>('/playback/sessions/fixture/output/claim','POST',{takeover:false});
 ingest(claim.session);endpoint.acceptClaim(claim,performance.now());
})());
document.querySelector('#disconnect')!.addEventListener('click',()=>void(async()=>{
 await control({disconnected:true});await Reflect.apply(Reflect.get(endpoint,'report'),endpoint,[]);
})());
document.querySelector('#pause')!.addEventListener('click',()=>void(async()=>{
 endpoint.beginCommand('pause','fixture-pause');
 const result=await api<{session:PlaybackState}>('/playback/sessions/'+current.id+'/commands','POST',{
  command_id:'fixture-pause',expected_version:current.version,action:'pause'});
 ingest(result.session);endpoint.finishCommand('fixture-pause');
})());
document.querySelector('#reconnect')!.addEventListener('click',()=>void(async()=>{
 await control({disconnected:false});const result=await continuity.reconnect(()=>endpoint.position(),()=>false);
 if(result){ingest(result.claim.session);endpoint.acceptClaim(result.claim,result.started,result.ticket);}
})());
Object.assign(window,{coreContinuityTest:{audio,continuity,errors,state:()=>current,position:()=>endpoint.position()}});
window.addEventListener('pagehide',()=>{endpoint.dispose();continuity.close();},{once:true});
