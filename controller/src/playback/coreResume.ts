import type {PlaybackState,QueueEntry} from './types';

export type SavedOriginal={id:string;sha256:string;bytes:number};
export type ResumeQueue={schema:1;id:string;name:string;queue:QueueEntry[];original:string[];
  current_entry_id:string;playback_id:string;repeat_mode:PlaybackState['repeat_mode'];shuffled:boolean;resources:SavedOriginal[]};
export type ResumeCursor={id:string;entry_id:string;playback_id:string;position:number};

/** Persist device music, never a Core output lease, token or automatic takeover baseline. */
export function resumeQueue(state:PlaybackState,original:string[],resources:SavedOriginal[]):ResumeQueue|null {
  if(!state.current_entry_id||!state.queue?.length)return null;
  return {schema:1,id:state.id,name:state.name,queue:state.queue.map(entry=>({id:entry.id,asset_id:entry.asset_id,
    ...(entry.provider_id?{provider_id:entry.provider_id}:{}),
    origin:entry.origin??{kind:'offline',evaluated_at:new Date().toISOString()},
    track:{id:entry.track.id,library_id:entry.track.library_id,metadata:entry.track.metadata,available:entry.track.available}})),
    original,current_entry_id:state.current_entry_id,playback_id:state.playback_id,repeat_mode:state.repeat_mode,shuffled:state.shuffled,
    resources:resources.map(({id,sha256,bytes})=>({id,sha256,bytes}))};
}

const object=(value:unknown):value is Record<string,unknown>=>!!value&&typeof value==='object'&&!Array.isArray(value);
const text=(value:unknown):value is string=>typeof value==='string'&&!!value;
export function readResume(value:unknown,cursor:unknown) {
  if(value===undefined||value===null)return null;
  const invalid=()=>{throw Error('마지막 큐 정보를 확인할 수 없습니다. 저장 목록에서 다시 재생하세요.');};
  if(!object(value)||value.schema!==1||!text(value.id)||!text(value.name)||!text(value.current_entry_id)||!text(value.playback_id)||
    typeof value.repeat_mode!=='string'||!['off','all','one'].includes(value.repeat_mode)||typeof value.shuffled!=='boolean'||
    !Array.isArray(value.queue)||!value.queue.length||!Array.isArray(value.original)||!Array.isArray(value.resources))return invalid();
  const entries=new Set<string>();
  for(const entry of value.queue) {
    if(!object(entry)||!text(entry.id)||entries.has(entry.id)||!text(entry.asset_id)||!object(entry.track)||
      entry.track.id!==entry.asset_id||!text(entry.track.library_id)||!object(entry.track.metadata)||typeof entry.track.available!=='boolean'||
      !object(entry.origin)||!text(entry.origin.kind)||!text(entry.origin.evaluated_at))return invalid();
    entries.add(entry.id);
  }
  if(!entries.has(value.current_entry_id)||value.original.length!==entries.size||new Set(value.original).size!==entries.size||
    value.original.some(id=>typeof id!=='string'||!entries.has(id)))return invalid();
  const assets=new Set<string>();
  for(const resource of value.resources) {
    if(!object(resource)||!text(resource.id)||assets.has(resource.id)||typeof resource.sha256!=='string'||
      !/^[a-f0-9]{64}$/.test(resource.sha256)||!Number.isSafeInteger(resource.bytes)||Number(resource.bytes)<=0)return invalid();
    assets.add(resource.id);
  }
  const snapshot:ResumeQueue={schema:1,id:value.id,name:value.name,queue:value.queue as QueueEntry[],original:value.original as string[],
    current_entry_id:value.current_entry_id,playback_id:value.playback_id,repeat_mode:value.repeat_mode as PlaybackState['repeat_mode'],
    shuffled:value.shuffled,resources:value.resources as SavedOriginal[]};
  // A position from a different queue/occurrence/decoder must never move this song.
  const matched=object(cursor)&&cursor.id===snapshot.id&&cursor.entry_id===snapshot.current_entry_id&&cursor.playback_id===snapshot.playback_id;
  if(!matched||!object(cursor)||typeof cursor.position!=='number'||!Number.isFinite(cursor.position)||cursor.position<0)return invalid();
  const current=snapshot.queue.find(entry=>entry.id===snapshot.current_entry_id)!;
  const duration=Number(current.track.metadata.duration);
  const position=Number.isFinite(duration)&&duration>0?Math.min(duration,cursor.position):cursor.position;
  return {snapshot,current,position};
}
