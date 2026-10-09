import {BrowserEndpoint} from '../src/playback/BrowserEndpoint';
import type {Api,PlaybackState} from '../src/playback/types';

const audio=new Audio();audio.muted=true;
const state={id:'fixture',version:1,transport_revision:1,seek_revision:1,playback_id:'fixture-play',current_entry_id:'fixture-entry',
  current:{id:'fixture-entry',track:{metadata:{duration:40}}},desired_state:'playing',desired_position:7,position:7,
  queue:[{id:'fixture-entry'}],output:{id:'fixture-browser',generation:1,connected:true}} as unknown as PlaybackState;
const tickets:number[]=[],reports:Array<{state:string;position:number;error:string|null}>=[];
const api=(async(url:string,_method:string,body:Record<string,unknown>)=>{
  if(url.endsWith('/ticket')){
    tickets.push(Number(body.start));
    const response=await fetch('/tests/recovery-ticket');
    if(!response.ok)throw Object.assign(Error('fixture unavailable'),{status:response.status});
    return {url:'/tests/recovery-audio.wav',entry_id:state.current_entry_id,playback_id:state.playback_id};
  }
  reports.push({state:String(body.state),position:Number(body.position),error:body.error as string|null});
  return {session:state,lease_seconds:15};
}) as Api;
const endpoint=new BrowserEndpoint(audio,api,'fixture-browser',s=>endpoint.update(s),async()=>{},()=>{},()=>{});
document.querySelector('#start')!.addEventListener('click',()=>endpoint.acceptClaim({session:state,lease_token:'fixture',lease_seconds:15} as never,performance.now()));
document.querySelector('#pause')!.addEventListener('click',()=>{
  endpoint.beginCommand('pause','pause');
  Object.assign(state,{version:2,transport_revision:2,desired_state:'paused'});
  endpoint.update(state);endpoint.finishCommand('pause');
});
Object.assign(window,{browserRecoveryTest:{audio,tickets,reports,state,position:()=>endpoint.position(),dispose:()=>endpoint.dispose()}});
window.addEventListener('pagehide',()=>endpoint.dispose(),{once:true});
