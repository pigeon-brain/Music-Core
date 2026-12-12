import {eventId} from '../listening';
import type {Api,CommandResult,PlaybackState} from './types';

export async function enableAutomaticRecommendation(api:Api,latest:()=>PlaybackState|null,initial:PlaybackState){
  const session=initial.id,seed=initial.current?.asset_id,entry=initial.current_entry_id;
  if(!seed)throw new Error('먼저 곡을 선택하세요.');
  function ready(current:PlaybackState|null){
    if(!current||current.id!==session)throw new Error('재생 세션이 바뀌었습니다. 다시 켜세요.');
    if(current.repeat_mode!=='off'||current.shuffled)throw new Error('반복과 셔플을 끈 뒤 자동 추천을 사용할 수 있습니다.');
    if(current.current_entry_id!==entry||current.current?.asset_id!==seed)
      throw new Error('재생 곡이 바뀌었습니다. 현재 곡으로 다시 켜세요.');
    return current;
  }
  ready(initial);
  const recipe={sources:[{name:'곡 기반 추천',kind:'sonic',weight:100,seed_asset_id:seed,fallback:'metadata'}],count:30,
    artist_gap:0,album_gap:0,exclude_recent:30};
  const preview=await api<{selected:number;warnings:string[]}>('/discovery/preview','POST',{recipe});
  if(!preview.selected)throw new Error(preview.warnings.join(' ')||'현재 곡의 추천 후보가 없습니다.');
  ready(latest());
  const recipes=await api<{id:string;name:string;version:number}[]>('/mix/recipes');
  const saved=recipes.find(value=>value.id===session);
  if(saved&&!saved.name.startsWith('자동 추천 · '))throw new Error('기존 믹스를 보존하기 위해 자동 추천을 시작하지 않았습니다.');
  const current=ready(latest());
  await api('/mix/recipes/'+session,'PUT',{name:'자동 추천 · '+current.name,recipe,expected_version:saved?.version??0});
  // Use the latest version for CAS, leaving concurrent manual edits intact.
  const configured=ready(latest());
  return api<CommandResult>(`/playback/sessions/${session}/autodj`,'PUT',{
    command_id:eventId(),expected_version:configured.version,enabled:true,recipe_id:session,
    target:20,low_water:5,sonic_seed_mode:'current'});
}
