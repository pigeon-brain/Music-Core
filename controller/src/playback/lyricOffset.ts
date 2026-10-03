import {useSyncExternalStore} from 'react';
import {playerConnection} from '../connectionBridge';
export const lyricAssetKey=(track?:{id:string;library_id:string})=>track?`${playerConnection?.id||location.origin}:${track.library_id}:${track.id}`:undefined;
const key='music-core.lyric-offsets',event='music-core-lyric-offset';
const subscribe=(notify:()=>void)=>{window.addEventListener(event,notify);window.addEventListener('storage',notify);return()=>{window.removeEventListener(event,notify);window.removeEventListener('storage',notify);};};
let cached='',values:Record<string,number>={};
function read():Record<string,number>{try{const raw=localStorage.getItem(key)||'{}';if(raw!==cached){const value=JSON.parse(raw);values=value&&typeof value==='object'&&!Array.isArray(value)?value:{};cached=raw;}return values;}catch{return {};}}
export function useLyricOffset(assetKey?:string){
 const value=useSyncExternalStore(subscribe,()=>{const v=assetKey?read()[assetKey]:0;return Number.isFinite(v)?Math.max(-10,Math.min(10,v)):0;});
 return [value,(next:number)=>{if(!assetKey||!Number.isFinite(next))return;const all={...read()};delete all[assetKey];if(next)all[assetKey]=Math.round(Math.max(-10,Math.min(10,next))*10)/10;
   try{localStorage.setItem(key,JSON.stringify(Object.fromEntries(Object.entries(all).slice(-128))));window.dispatchEvent(new Event(event));}catch{/* Optional preference. */}
 }] as const;
}
