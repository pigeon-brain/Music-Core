import {useEffect, useRef, useState} from 'react';
import type {PlaybackClient} from './usePlayback';
import {playerVisible,observePlayerVisibility} from './visibility';

/** Animate controls locally without turning UI refreshes into server reports. */
export function usePlaybackPosition(client: PlaybackClient, enabled=true) {
  const state=client.state;
  const seed=useRef({key:'',position:0,time:performance.now()});
  const speed=state?.output.id===client.clientId?client.tools.state.speed:1;
  const key=`${state?.playback_id}:${state?.transport_revision}:${state?.reported_sequence}:${state?.position}:${state?.observed_state}:${speed}`;
  if(seed.current.key!==key)seed.current={key,position:state?.position||0,time:client.positionSnapshot?.().receivedAt??performance.now()};
  const [,tick]=useState(0);
  useEffect(()=>{
    if(!enabled || !state?.output.connected || state.observed_state!=='playing')return;
    let timer:ReturnType<typeof setInterval>|undefined;
    const visibility=()=>{clearInterval(timer);timer=undefined;if(playerVisible()){tick(n=>n+1);timer=setInterval(()=>tick(n=>n+1),250);}};
    visibility();const stop=observePlayerVisibility(visibility);
    return ()=>{clearInterval(timer);stop();};
  },[enabled,state?.output.connected,state?.observed_state]);
  const local=client.localPosition?.();
  const elapsed=state?.output.connected&&state.observed_state==='playing'?(performance.now()-seed.current.time)/1000:0;
  return Math.min(Number(state?.current?.track.metadata.duration)||Infinity,local??seed.current.position+elapsed*speed);
}
