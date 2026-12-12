import {Radio} from 'lucide-react';
import type {PlaybackClient} from './usePlayback';
import './albumContinuation.css';
type Client=Pick<PlaybackClient,'state'|'replace'|'automaticRecommendation'>;
export async function playAlbumThenRecommendations(client:Client,albumId:string){
 const current=client.state;
 if(!current||current.device_offline)throw Error('Core에 연결된 재생 세션이 필요합니다.');
 if(current.repeat_mode!=='off'||current.shuffled)throw Error('반복과 셔플을 끈 뒤 사용할 수 있습니다.');
 const sessionId=current.id;
 await client.replace({catalog:{kind:'album',album_id:albumId}});
 if(client.state?.id!==sessionId)throw Error('재생 세션이 바뀌어 자동 추천을 켜지 않았습니다.');
 try{await client.automaticRecommendation(true);}catch{throw Error('앨범 재생은 시작했지만 자동 추천을 켜지 못했습니다. 연결과 추천 설정을 확인한 뒤 다시 켜세요.');}
}
export default function AlbumContinuation({client,albumId,disabled,run}:{client:PlaybackClient;albumId:string;disabled:boolean;run:(work:()=>Promise<void>)=>void}){
 const current=client.state,incompatible=!!current&&(current.repeat_mode!=='off'||current.shuffled);
 return <details className="album-continuation"><summary><Radio size={16}/>앨범 이후 이어 듣기</summary>
  <p>현재 큐를 이 앨범으로 바꿔 재생하고, 앨범 뒤에 추천곡을 이어갑니다. 음향 분석이 없으면 아티스트·장르를 사용합니다.</p>
  {incompatible&&<p>반복·셔플을 끈 뒤 사용할 수 있습니다.</p>}
  <button disabled={disabled||client.busy||!current||current.device_offline||incompatible} onClick={()=>run(()=>playAlbumThenRecommendations(client,albumId))}>앨범 재생 후 추천 이어 듣기</button>
 </details>;
}
