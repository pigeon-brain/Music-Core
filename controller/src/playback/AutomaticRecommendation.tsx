import {Radio} from 'lucide-react';
import {isDirectConnection} from '../connectionBridge';
import type {PlaybackClient} from './usePlayback';
import './automaticRecommendation.css';

export default function AutomaticRecommendation({client,run}:{client:PlaybackClient;run:(work:()=>Promise<unknown>)=>void}){
  if(isDirectConnection()||client.state?.device_offline)return null;
  const state=client.state,enabled=!!state?.auto_dj?.enabled;
  const incompatible=!!state&&(state.repeat_mode!=='off'||state.shuffled);
  return <section className="automatic-recommendation" aria-label="자동 추천 설정">
    <Radio size={20} aria-hidden="true"/>
    <div><strong>자동 추천</strong><p>{enabled?'재생목록 뒤에 추천 곡을 자동으로 이어갑니다.':'현재 곡의 음향 분석 또는 아티스트·장르로 이어 듣기'}</p>
      {!enabled&&incompatible&&<small>반복·셔플을 끈 뒤 사용할 수 있습니다. 현재 재생 순서는 그대로 유지합니다.</small>}
      {enabled&&state?.auto_dj?.message&&<small role="status">{state.auto_dj.message}</small>}</div>
    <button role="switch" aria-label="자동 추천" aria-checked={enabled} disabled={client.busy||(!enabled&&(!state?.current||incompatible))}
      onClick={()=>run(()=>client.automaticRecommendation(!enabled))}>{enabled?'켜짐':'사용'}</button>
  </section>;
}
