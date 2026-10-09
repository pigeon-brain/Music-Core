import {BrowserEqualizer,eqDefault,type EqualizerState} from './equalizer';
import {readReplayGain,replayGainMultiplier,replayGainEvent} from './replayGain';
export type PlaybackToolsState={speed:number;deadline:number|null;finishTrack:boolean;waiting:boolean;ready:boolean;equalizer?:EqualizerState};
export type PlaybackToolsPatch={speed?:number;minutes?:number;finishTrack?:boolean;equalizer?:{enabled:boolean;bands:number[]}};
export const initialTools:PlaybackToolsState={speed:1,deadline:null,finishTrack:false,waiting:false,ready:false,equalizer:eqDefault()};
/** Device timer; deadlines use monotonic time, and only this output may be paused. */
export class BrowserPlaybackTools {
 state:PlaybackToolsState={...initialTools,ready:true};
 private timeout:ReturnType<typeof setTimeout>|undefined;
 private eq:BrowserEqualizer;
 private due=0;
 private paused=false;
 private metadata:Record<string,unknown>|null=null;
 constructor(private audio:HTMLAudioElement,private owns:()=>boolean,private pause:()=>Promise<unknown>,private changed:(value:PlaybackToolsState)=>void,private failed:(error:unknown)=>void){
  this.eq=new BrowserEqualizer(audio);this.state.equalizer=this.eq.state;
  window.addEventListener(replayGainEvent,this.normalize);
  try{const speed=Number(localStorage.getItem('music-core.playback-speed'));if(speed>=.5&&speed<=2)this.state.speed=speed;}catch{/* Optional preference. */}
  audio.defaultPlaybackRate=this.state.speed;audio.playbackRate=this.state.speed;audio.preservesPitch=true;
  audio.addEventListener('ended',this.ended);audio.addEventListener('play',this.play);audio.addEventListener('ratechange',this.rate);
  this.publish();
 }
 private publish(){this.changed({...this.state});}
 private normalize=()=>{try{this.eq.normalize(replayGainMultiplier(this.metadata,readReplayGain()));}catch{this.failed(Error('이 출력에서 음량 보정을 적용하지 못했습니다.'));}};
 track(metadata:Record<string,unknown>|null){this.metadata=metadata;this.normalize();}
 private rate=()=>{this.state.speed=this.audio.playbackRate;this.publish();};
 private play=()=>{this.paused=false;};
 private ended=(event:Event)=>{if(!this.state.deadline||performance.now()<this.due)return;event.stopImmediatePropagation();this.stop();};
 private stop(){this.cancel();if(!this.owns())return;this.paused=true;void this.pause().catch(error=>{this.audio.pause();this.failed(error);});}
 blocked(){return this.paused;}
 resume(){this.paused=false;}
 async set(patch:PlaybackToolsPatch){
  if(!this.owns())throw new Error('이 기기에서 재생할 때 사용할 수 있습니다.');
  if(patch.speed!==undefined&&(!Number.isFinite(patch.speed)||patch.speed<.5||patch.speed>2))throw new Error('재생 속도는 0.5~2배입니다.');
  if(patch.minutes!==undefined&&(!Number.isFinite(patch.minutes)||patch.minutes<0||patch.minutes>180))throw new Error('수면 타이머는 최대 180분입니다.');
  if(patch.equalizer!==undefined){this.state.equalizer=await this.eq.set(patch.equalizer);}
  if(patch.speed!==undefined){this.state.speed=patch.speed;this.audio.defaultPlaybackRate=patch.speed;this.audio.playbackRate=patch.speed;this.audio.preservesPitch=true;try{localStorage.setItem('music-core.playback-speed',String(patch.speed));}catch{/* Optional preference. */}}
  if(patch.minutes!==undefined){this.cancel();
   if(patch.minutes>0){const ms=patch.minutes*60000;this.due=performance.now()+ms;this.state.deadline=Date.now()+ms;this.state.finishTrack=!!patch.finishTrack;
    this.timeout=setTimeout(()=>{if(!this.owns()){this.cancel();return;}if(this.state.finishTrack&&!this.audio.paused&&!this.audio.ended){this.state.waiting=true;this.publish();}else this.stop();},ms);}
  }
  this.publish();return this.state;
 }
 cancel(){clearTimeout(this.timeout);this.timeout=undefined;this.state.deadline=null;this.state.waiting=false;this.state.finishTrack=false;this.publish();}
 dispose(){window.removeEventListener(replayGainEvent,this.normalize);this.eq.dispose();this.cancel();this.audio.removeEventListener('ended',this.ended);this.audio.removeEventListener('play',this.play);this.audio.removeEventListener('ratechange',this.rate);}
}
