type StorageLike=Pick<Storage,'getItem'|'setItem'>;
import type {PlaybackState} from './types';
const key=(scope:string)=>'music-core.last-session:'+scope;
export function rememberedSession(storage:StorageLike,scope:string):string|null {
  if(!scope)return null;
  try {const value=storage.getItem(key(scope));return value&&value.length<=200&&!/[\u0000-\u0020/\\?#]/.test(value)?value:null;}
  catch{return null;}
}
export function rememberSession(storage:StorageLike,scope:string,id:string) {
  if(!scope||!id||id.startsWith('offline:'))return;
  try{if(storage.getItem(key(scope))!==id)storage.setItem(key(scope),id);}catch{/* Private mode must not interrupt playback. */}
}

/** Resolve the latest server state at the click, never persist an output lease. */
export async function resumeServerSession(input:{getState:()=>PlaybackState|null;valid:()=>boolean;refresh:()=>Promise<unknown>;owns:()=>boolean;prepare:()=>void;claim:()=>Promise<unknown>;play:()=>Promise<unknown>;clientId:string}) {
  const id=input.getState()?.id;
  if(!id||input.getState()?.device_offline)throw Error('Core 재생 세션을 확인하세요.');
  await input.refresh();
  if(!input.valid())return false;
  const current=input.getState();
  if(!current||current.id!==id||!current.current?.track.available)throw Error('재생할 곡의 파일 연결을 확인하세요.');
  if(current.output.connected&&current.output.id!==input.clientId)throw Error('다른 기기에서 재생 중입니다. 출력 기기에서 전환할 수 있습니다.');
  input.prepare();
  if(!input.owns())await input.claim();
  if(!input.valid()||input.getState()?.id!==id)return false;
  await input.play();
  return true;
}
