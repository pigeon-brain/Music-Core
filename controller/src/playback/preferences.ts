import {useSyncExternalStore} from 'react';

export type PlaybackPreferences={restartPrevious:boolean;restartPreviousSeconds:number;mixCount:number;keepScreenAwake:boolean};
export const playbackDefaults:PlaybackPreferences={restartPrevious:true,restartPreviousSeconds:3,mixCount:30,keepScreenAwake:false};
export const mixSizes=[20,30,50,100,200] as const;
export const playbackPreferenceKey='music-core.playback-preferences';
export const playbackPreferenceEvent='music-core.playback-preferences';
export function validatePlaybackPreferences(value:unknown):PlaybackPreferences {
  const p=value as PlaybackPreferences;
  if(!p||typeof p.restartPrevious!=='boolean'||typeof p.keepScreenAwake!=='boolean'||!mixSizes.includes(p.mixCount as typeof mixSizes[number]))throw Error('재생 설정 값을 확인하세요.');
  const seconds=p.restartPreviousSeconds===undefined?playbackDefaults.restartPreviousSeconds:p.restartPreviousSeconds;
  if(!Number.isInteger(seconds)||seconds<1||seconds>30)throw Error('다시 시작 기준은 1~30초로 설정하세요.');
  return {restartPrevious:p.restartPrevious,restartPreviousSeconds:seconds,mixCount:p.mixCount,keepScreenAwake:p.keepScreenAwake};
}
export function readPlaybackPreferences():PlaybackPreferences {
  try{return validatePlaybackPreferences(JSON.parse(localStorage.getItem(playbackPreferenceKey)||'null'));}catch{return {...playbackDefaults};}
}
const subscribe=(listener:()=>void)=>{window.addEventListener(playbackPreferenceEvent,listener);window.addEventListener('storage',listener);return()=>{window.removeEventListener(playbackPreferenceEvent,listener);window.removeEventListener('storage',listener);};};
// A primitive snapshot avoids new-object render loops in useSyncExternalStore.
export function usePlaybackPreferences(){
  const text=useSyncExternalStore(subscribe,()=>JSON.stringify(readPlaybackPreferences()));
  const value:PlaybackPreferences=JSON.parse(text);
  return {...value,change:(patch:Partial<PlaybackPreferences>)=>{
    const next=validatePlaybackPreferences({...readPlaybackPreferences(),...patch});
    localStorage.setItem(playbackPreferenceKey,JSON.stringify(next));window.dispatchEvent(new Event(playbackPreferenceEvent));
  }};
}

/** Only the common player's previous button restarts; queue row selection stays explicit. */
export function previousAction(restart:boolean,current:boolean,position:number,seconds=3):'seek'|'previous'{return restart&&current&&Number.isFinite(position)&&position>=seconds?'seek':'previous';}
