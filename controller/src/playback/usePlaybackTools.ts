import {useEffect,useRef,useState,type RefObject} from 'react';
import {BrowserPlaybackTools,initialTools,type PlaybackToolsState,type PlaybackToolsPatch} from './BrowserPlaybackTools';
import {nativeRequest,NativeEndpoint} from './NativeEndpoint';
export function usePlaybackTools(audio:RefObject<HTMLAudioElement|null>,enabled:boolean,owns:()=>boolean,pause:()=>Promise<unknown>,failed:(message:string)=>void){
 const [state,setState]=useState(initialTools),browser=useRef<BrowserPlaybackTools|null>(null);
 const track=useRef<Parameters<BrowserPlaybackTools['track']>>([null,false]);
 const current=useRef({owns,pause,failed});current.current={owns,pause,failed};
 useEffect(()=>{if(!enabled)return;
  if(NativeEndpoint.present())return;
  if(!audio.current)return;
  const tools=new BrowserPlaybackTools(audio.current,()=>current.current.owns(),()=>current.current.pause(),setState,error=>current.current.failed(error instanceof Error?error.message:'타이머 정지 실패'));
  browser.current=tools;tools.track(...track.current);return()=>{tools.dispose();browser.current=null;};
 },[audio,enabled]);
 const refresh=async()=>{if(!enabled||!NativeEndpoint.present())return;setState(await nativeRequest<PlaybackToolsState>('playback-options'));};
 const change=async(patch:PlaybackToolsPatch)=>{
  if(!current.current.owns())throw new Error('이 기기에서 재생할 때 사용할 수 있습니다.');
  if(NativeEndpoint.present()){const result=await nativeRequest<PlaybackToolsState>('playback-options',patch);setState(result);return result;}
  if(!browser.current)throw new Error('재생 출력을 준비하는 중입니다.');return browser.current.set(patch);
 };
 return {state,change,refresh,setTrackLevel:(level:number|null)=>{
  if(!browser.current){if(level!==null)throw new Error('음량을 적용할 출력을 준비하지 못했습니다.');return;}
  browser.current.setTrackLevel(level);
 },track:(...value:Parameters<BrowserPlaybackTools['track']>)=>{
  track.current=value;browser.current?.track(...value);
 },blocked:()=>!!browser.current?.blocked(),resume:()=>browser.current?.resume(),cancel:()=>browser.current?.cancel()};
}
