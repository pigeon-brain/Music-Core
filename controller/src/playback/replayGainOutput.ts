import {connectionRequest,packagedHost} from '../connectionBridge';
import {replayGainOutput,type ReplayGainOutput} from './replayGain';

// Playback and the settings screen share one local-only probe. Ordinary web
// players have no verified OS endpoint identity.
let output:ReplayGainOutput|null=null;
let timer:ReturnType<typeof setTimeout>|undefined;
let request:AbortController|undefined;
const listeners=new Set<(output:ReplayGainOutput|null)=>void>();

async function poll(){
 const pending=new AbortController();
 request=pending;
 let next:ReplayGainOutput|null=null;
 try{next=replayGainOutput(await connectionRequest('gain-output',undefined,pending.signal));}catch{/* Use the default profile. */}
 if(request!==pending||!listeners.size)return;
 request=undefined;
 if(output?.id!==next?.id||output?.name!==next?.name){
  output=next;
  listeners.forEach(listener=>listener(output));
 }
 if(listeners.size&&!request)timer=setTimeout(poll,5000);
}

export function subscribeGainOutput(listener:(output:ReplayGainOutput|null)=>void){
 if(!packagedHost())return ()=>{};
 const start=!listeners.size;
 listeners.add(listener);listener(output);
 if(start)void poll();
 return ()=>{
  listeners.delete(listener);
  if(listeners.size)return;
  clearTimeout(timer);
  request?.abort();request=undefined;output=null;
 };
}
