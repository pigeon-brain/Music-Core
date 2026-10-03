import {useEffect,useRef,useSyncExternalStore} from 'react';
import {NativeEndpoint,nativeRequest} from './NativeEndpoint';
import {connectionRequest} from '../connectionBridge';
import {ScreenAwake,type ScreenStatus} from './ScreenAwake';
import {usePlaybackPreferences} from './preferences';

let manager:ScreenAwake|undefined,status:ScreenStatus='off';
const event='music-core.screen-awake';
function screenManager(){
  if(!manager){
    let platformCalls=Promise.resolve<unknown>(undefined);
    manager=new ScreenAwake(async()=>{
      if(NativeEndpoint.present()||window.MusicCoreHost){
        const request=(active:boolean)=>{const next=platformCalls.catch(()=>{}).then(()=>NativeEndpoint.present()?nativeRequest<{active:boolean}>('screen-awake',{active}):connectionRequest<{active:boolean}>('screen-awake',{active}));platformCalls=next;return next;};
        if(!(await request(true)).active)throw Error('Screen is hidden');return {release:()=>request(false)};
      }
      if(!navigator.wakeLock)throw Error('Screen wake lock unavailable');
      const lease=await navigator.wakeLock.request('screen');
      return {release:()=>lease.release(),onRelease:listener=>lease.addEventListener('release',listener,{once:true})};
    },value=>{status=value;window.dispatchEvent(new Event(event));});
    manager.visibility(!document.hidden);
    document.addEventListener('visibilitychange',()=>manager!.visibility(!document.hidden));
    window.addEventListener('pagehide',()=>manager!.visibility(false));
    window.addEventListener('pageshow',()=>manager!.visibility(!document.hidden));
  }
  return manager;
}
export function useScreenAwake(playingHere:boolean){
  const {keepScreenAwake}=usePlaybackPreferences(),id=useRef(Symbol('playback-screen'));
  useEffect(()=>{const m=screenManager();m.set(id.current,keepScreenAwake&&playingHere);return()=>m.remove(id.current);},[keepScreenAwake,playingHere]);
}
const subscribe=(listener:()=>void)=>{window.addEventListener(event,listener);return()=>window.removeEventListener(event,listener);};
export function useScreenAwakeStatus(){return useSyncExternalStore(subscribe,()=>status);}
