export type ReplayGainMode='off'|'track'|'album';
export type ReplayGainSettings={mode:ReplayGainMode;preamp:number};
export const replayGainKey='music-core.replay-gain';
export const replayGainEvent=replayGainKey;
export function validateReplayGain(value:unknown):ReplayGainSettings {
 const v=value as ReplayGainSettings;
 if(!v||!['off','track','album'].includes(v.mode)||!Number.isFinite(v.preamp)||v.preamp< -12||v.preamp>12)throw Error('음량 보정 설정을 확인하세요.');
 return {mode:v.mode,preamp:v.preamp};
}
export function readReplayGain():ReplayGainSettings {try{return validateReplayGain(JSON.parse(localStorage.getItem(replayGainKey)||'null'));}catch{return {mode:'off',preamp:0};}}
function numeric(value:unknown,gain:boolean):number|null {
 if(Array.isArray(value))value=value[0];
 if(typeof value==='string') {const text=value.trim();if(!(gain?/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)\s*(?:dB)?$/i:/^(?:\d+(?:\.\d*)?|\.\d+)$/).test(text))return null;value=Number(text.replace(/\s*dB$/i,''));}
 return typeof value==='number'&&Number.isFinite(value)&&(gain?value>=-60&&value<=60:value>0&&value<=64)?value:null;
}
/** No analysis/resampling. Missing tags preserve original level. Without a
 * trusted peak, positive gains are capped at unity to prevent clipping. */
export function replayGainMultiplier(metadata:Record<string,unknown>|null,settings:ReplayGainSettings):number {
 if(!metadata||settings.mode==='off')return 1;
 let mode=settings.mode,gain=numeric(metadata[`replaygain_${mode}_gain`],true);
 if(gain===null&&mode==='album'){mode='track';gain=numeric(metadata.replaygain_track_gain,true);}
 if(gain===null)return 1;
 const peak=numeric(metadata[`replaygain_${mode}_peak`],false);
 return Math.min(10**((gain+settings.preamp)/20),peak===null?1:1/peak);
}
