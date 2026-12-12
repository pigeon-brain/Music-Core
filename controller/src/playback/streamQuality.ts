export type StreamPreferences = {mode:'auto'|'original'|'custom'; network_mode:'auto'|'metered'|'unmetered';
  metered_kbps:number; unmetered_kbps:number; bluetooth_kbps:number; custom_kbps:number};
export type StreamContext = {profile_id:string; network:'metered'|'unmetered'|'unknown'; route?:string;
  network_status?:string;
  device_name?:string; route_verified?:boolean; max_sample_rate?:number|null;
  pcm_sample_rate?:number|null; pcm_encoding?:string|null; max_stream_kbps?:number|null;
  platform?:'android'|'windows'|'linux'|'browser'; route_status?:string;
  os_sample_rate?:number;os_encoding?:string;os_channels?:number;os_format_source?:string;
  mix_sample_rate?:number;mix_encoding?:string;
  bluetooth_codec?:string;bluetooth_sample_rate?:number;bluetooth_bit_depth?:number;bluetooth_status?:string};
export type StreamDecision = {mode:string; source:{codec:string; sample_rate:number|null; bit_depth:number|null; kbps:number|null};
  profile:{codec:string; kbps?:number; sample_rate:number; bit_depth?:number}|null; start:number; limit_kbps:number|null; reasons:string[]; lossy:boolean};
export type QualityState = {version:number; preferences:StreamPreferences; context:StreamContext|null; stream:StreamDecision|null};

let fallback:string|undefined;
declare global {interface Window {MusicCoreDesktop?:{platform:string;snapshot:()=>Promise<Partial<StreamContext>>}}}
let desktop:Partial<StreamContext>={};
let desktopAt=0,desktopPending:Promise<void>|null=null;
export async function refreshDesktopContext(force=false) {
  if(typeof window==='undefined'||!window.MusicCoreDesktop)return;
  if(desktopPending)return desktopPending;
  if(!force&&Date.now()-desktopAt<15000)return;
  desktopPending=(async()=>{try {desktop=await window.MusicCoreDesktop!.snapshot();}
    catch {desktop={route:'unknown',route_verified:false,route_status:'데스크톱 출력 정보를 읽지 못했습니다.'};}
    finally {desktopAt=Date.now();desktopPending=null;}})();
  return desktopPending;
}
export function qualityContextKey(context=browserContext(), previous?:StreamContext) {
  // Decoder replacement can temporarily remove its OS audio session. That is not
  // evidence that the user changed devices. Reports still contain the raw context.
  const route=!context.route_verified && previous?.route_verified ? previous : context;
  return JSON.stringify([context.network,route.route,route.route_verified,route.max_sample_rate,route.os_sample_rate,context.max_stream_kbps]);
}
export function streamProfileKey(stream?:Pick<StreamDecision,'profile'>) {
  const p=stream?.profile as (NonNullable<StreamDecision['profile']> & {channels?:number})|null|undefined;
  return p ? JSON.stringify([p.codec,p.kbps,p.sample_rate,p.bit_depth,p.channels]) : 'original';
}
export function browserProfileId() {
  const key='music-core.stream-profile';
  try {
    const saved=localStorage.getItem(key);
    if(saved && /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/i.test(saved)) return saved;
    const value=crypto.randomUUID();localStorage.setItem(key,value);return value;
  } catch {return fallback ||= crypto.randomUUID();}
}
export function browserContext(hostname=location.hostname):StreamContext {
  const connection=(navigator as Navigator & {connection?:{type?:string;saveData?:boolean}}).connection;
  const network=['localhost','127.0.0.1','[::1]'].includes(hostname) ? 'unmetered' : connection?.saveData || connection?.type==='cellular' ? 'metered' :
    ['wifi','ethernet'].includes(connection?.type || '') ? 'unmetered' : 'unknown';
  return {network,route:'unknown',route_verified:false,...desktop,profile_id:browserProfileId()};
}
