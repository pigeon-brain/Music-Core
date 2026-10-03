import {playbackPreferenceKey,validatePlaybackPreferences,type PlaybackPreferences} from './playback/preferences';
import {albumCoverSizeKey,albumCoverSizeMin,albumCoverSizeMax,normalizeAlbumView,type AlbumView} from './displayPreferences';
export type DisplayBackup = {format:'music-core-display-settings';version:1|2|3;created:string;preferences:{pageSize:number;collapsed:boolean;albumView:AlbumView;coverSize?:number;playback?:PlaybackPreferences}};
export function parseDisplayBackup(text:string):DisplayBackup {
  if(new TextEncoder().encode(text).length>16384)throw Error('화면 설정 파일은 16KiB까지 불러올 수 있습니다.');
  let value:any;try{value=JSON.parse(text);}catch{throw Error('JSON 설정 파일을 확인하세요.');}
  const p=value?.preferences;
  if(value?.format!=='music-core-display-settings'||![1,2,3].includes(value.version)||typeof value.created!=='string'||
    !p||![20,50,100].includes(p.pageSize)||typeof p.collapsed!=='boolean'||
    !(value.version===3?['grid','list','stack']:['grid','compact','list']).includes(p.albumView)||
    (value.version===3&&(!Number.isInteger(p.coverSize)||p.coverSize<albumCoverSizeMin||p.coverSize>albumCoverSizeMax)))
    throw Error('지원하는 Music Core 화면 설정 파일이 아닙니다.');
  // Return only portable display settings. Never restore arbitrary storage keys.
  return {format:'music-core-display-settings',version:value.version,created:value.created,preferences:{pageSize:p.pageSize,collapsed:p.collapsed,albumView:normalizeAlbumView(p.albumView),...(value.version===3?{coverSize:p.coverSize}:{}),...(value.version>=2?{playback:validatePlaybackPreferences(p.playback)}:{})}};
}
export function applyDisplayBackup(value:DisplayBackup,storage:Pick<Storage,'getItem'|'setItem'|'removeItem'>) {
  const p=value.preferences,entries=[['music-core-page-size',String(p.pageSize)],['music-core.sidebar-collapsed',String(p.collapsed)],['music-core.album-view',normalizeAlbumView(p.albumView)]];
  if(p.coverSize!==undefined){
    if(!Number.isInteger(p.coverSize)||p.coverSize<albumCoverSizeMin||p.coverSize>albumCoverSizeMax)throw Error('앨범 커버 크기를 확인하세요.');
    entries.push([albumCoverSizeKey,String(p.coverSize)]);
  }
  if(value.version>=2)entries.push([playbackPreferenceKey,JSON.stringify(validatePlaybackPreferences(p.playback))]);
  const previous=entries.map(([key])=>storage.getItem(key));
  try{for(const [key,next] of entries)storage.setItem(key,next);}
  catch(error){entries.forEach(([key],i)=>{try{previous[i]===null?storage.removeItem(key):storage.setItem(key,previous[i]!);}catch{/* Storage can become unavailable. */}});throw error;}
}
