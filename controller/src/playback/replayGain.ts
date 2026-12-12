export type ReplayGainMode='off'|'auto'|'track'|'album';
export type ReplayGainSettings={mode:ReplayGainMode;preamp:number};
export type ReplayGainOutput={id:string;name:string};
export type ReplayGainPreferences=ReplayGainSettings & {outputs:Record<string,ReplayGainSettings & {name:string}>};
export const replayGainKey='music-core.replay-gain';
export const replayGainEvent=replayGainKey;
export const maxReplayGainOutputs=24;
const gainOrder={track:['track'],album:['album','track']} as const;
const outputId=/^[a-f0-9]{32}$/;
export function validateReplayGain(value:unknown):ReplayGainSettings {
 const v=value as ReplayGainSettings;
 if(!v||!['off','auto','track','album'].includes(v.mode)||!Number.isFinite(v.preamp)||v.preamp< -12||v.preamp>12)throw Error('음량 보정 설정을 확인하세요.');
 return {mode:v.mode,preamp:v.preamp};
}
export function replayGainOutput(value:unknown):ReplayGainOutput|null {
 const item=value as ReplayGainOutput|null;
 return item&&typeof item.id==='string'&&item.id.length===32&&outputId.test(item.id)&&
  typeof item.name==='string'&&item.name.trim()&&item.name.length<=160?{id:item.id,name:item.name}:null;
}
export function replayGainPreferences(value:unknown):ReplayGainPreferences {
 const defaults=validateReplayGain(value),stored=(value as Partial<ReplayGainPreferences>).outputs;
 const outputs:ReplayGainPreferences['outputs']={};
 if(!stored||typeof stored!=='object'||Array.isArray(stored))return {...defaults,outputs};
 for(const [id,profile] of Object.entries(stored).slice(0,maxReplayGainOutputs)){
  const output=replayGainOutput({id,name:profile?.name});
  if(!output)continue;
  try{outputs[id]={...validateReplayGain(profile),name:output.name};}catch{/* Preserve other valid settings. */}
 }
 return {...defaults,outputs};
}
export function readReplayGain():ReplayGainPreferences {
 try{return replayGainPreferences(JSON.parse(localStorage.getItem(replayGainKey)||'null'));}
 catch{return {mode:'off',preamp:0,outputs:{}};}
}
export function replayGainForOutput(prefs:ReplayGainPreferences,id:string|null):ReplayGainSettings {
 return id&&Object.hasOwn(prefs.outputs,id)?prefs.outputs[id]:prefs;
}
function numeric(value:unknown,gain:boolean):number|null {
 if(Array.isArray(value))value=value[0];
 if(typeof value==='string') {const text=value.trim();if(!(gain?/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)\s*(?:dB)?$/i:/^(?:\d+(?:\.\d*)?|\.\d+)$/).test(text))return null;value=Number(text.replace(/\s*dB$/i,''));}
 return typeof value==='number'&&Number.isFinite(value)&&(gain?value>=-60&&value<=60:value>0&&value<=64)?value:null;
}
function r128Gain(value:unknown):number|null {
 if(typeof value==='string'&&value.length<=6&&value===value.trim()&&/^[+-]?[0-9]+$/.test(value))value=Number(value);
 // Opus comments use signed Q7.8 at -23 LUFS. Match ReplayGain's -18 LUFS
 // reference and leave the independent Opus header gain to the decoder.
 return typeof value==='number'&&Number.isInteger(value)&&value>=-32768&&value<=32767?value/256+5:null;
}
/** No analysis/resampling. Missing tags preserve original level. Without a
 * trusted peak, positive gains are capped at unity to prevent clipping. */
export function replayGainMultiplier(metadata:Record<string,unknown>|null,settings:ReplayGainSettings,albumContext=false):number {
 if(!metadata||settings.mode==='off')return 1;
 const modeOrder=settings.mode==='auto'?gainOrder[albumContext?'album':'track']:gainOrder[settings.mode];
 for(const mode of modeOrder){
  const replayGain=numeric(metadata[`replaygain_${mode}_gain`],true);
  const gain=replayGain??r128Gain(metadata[`r128_${mode}_gain`]);
  if(gain===null)continue;
  const peak=replayGain===null?null:numeric(metadata[`replaygain_${mode}_peak`],false);
  return Math.min(10**((gain+settings.preamp)/20),peak===null?1:1/peak);
 }
 return 1;
}
