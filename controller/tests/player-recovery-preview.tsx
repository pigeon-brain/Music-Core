import React,{useCallback,useState} from 'react';
import {createRoot} from 'react-dom/client';
import LibraryStorage from '../src/LibraryStorage';
import {PlaybackQueue} from '../src/playback/PlaybackView';
import {usePlayback} from '../src/playback/usePlayback';
import type {Api,PlaybackState} from '../src/playback/types';
import type {ScanJob} from '../src/types';
import '../src/style.css';
import '../src/settings.css';
import '../src/playback/nowPlaying.css';
const queue=Array.from({length:125},(_,i)=>({id:'occurrence-'+i,asset_id:'asset-'+i,origin:{kind:'manual',evaluated_at:''},track:{id:'asset-'+i,library_id:'fixture',available:true,metadata:{title:i===110?'日本 Ｓｏｎｇ':`곡 ${i+1}`,artist:['Fixture Artist'],album:'복원 확인',duration:180}}}));
let session:PlaybackState={id:'saved-core-session',name:'마지막 음악',version:1,queue_version:1,queue,queue_count:125,current_entry_id:queue[110].id,current:queue[110],playback_id:'one',transport_revision:1,seek_revision:1,desired_state:'paused',observed_state:'offline',desired_position:37.4,position:37.4,reported_at:null,reported_sequence:0,reported_error:null,repeat_mode:'all',shuffled:true,output:{id:null,label:null,generation:0,connected:false,expires_at:null},server_time:1,updated_at:''};
localStorage.setItem('music-core.last-session:fixture-scope',session.id);
const commands:string[]=[];
let other=false;
let rootStatus='identity_changed',catalogStatus='unavailable',delayDiagnostics=false;
const diagnostics={requests:0,aborts:0};
Object.assign(window,{diagnostics});
const api=(async(path:string,method?:string,body?:any,options?:{signal?:AbortSignal})=>{
 if(path.includes('/diagnostics')){
  diagnostics.requests++;
  if(delayDiagnostics)await new Promise<void>(resolve=>options?.signal?.addEventListener('abort',()=>{diagnostics.aborts++;resolve();},{once:true}));
  return {root_status:rootStatus,catalog_status:catalogStatus,checked_at:new Date().toISOString(),available:8796,
   missing:catalogStatus==='complete'?0:95,offset:0,limit:50,items:[{id:'missing',title:'복원할 곡 日本',path:'Album/아주 긴 경로 이름/원본.flac',bytes:'42'}]};
 }
 if(path==='/playback/sessions')return [{id:session.id,name:session.name,version:session.version}];
 if(path.endsWith('/output/claim')){commands.push('claim:'+body.takeover);session={...session,version:session.version+1,server_time:++session.server_time,output:{...session.output,id:body.client_id,generation:1,connected:true}};return {session,lease_token:'synthetic',lease_seconds:15};}
 if(path.includes('/commands')){commands.push(body.action);session={...session,version:session.version+1,desired_state:body.action==='play'?'playing':session.desired_state,server_time:++session.server_time};return {session};}
 if(path.includes('/ticket'))throw Error('이 fixture에서는 실제 오디오 출력은 검사하지 않습니다.');
 return {...session,output:other?{...session.output,id:'another-device',connected:true}:session.output};
}) as Api;
function Fixture(){const [error,setError]=useState(''),[show,setShow]=useState(true);
 const [job,setJob]=useState<ScanJob['status']>(new URLSearchParams(location.search).has('scan-failed')?'failed':'complete'),[scannedAt,setScannedAt]=useState<string|null>(null);
 const report=useCallback((s:string)=>setError(s),[]);const client=usePlayback(api,show,report,'',true,'fixture-scope');const run=(f:()=>Promise<unknown>)=>void f().catch(e=>setError(e.message));return <main style={{padding:16,maxWidth:1000,margin:'auto'}}>
 <h1>플레이어 복구 확인</h1><p>합성 음악·합성 저장소만 사용하는 개발 화면입니다.</p>
 <button onClick={()=>{other=!other;void client.refresh();}}>다른 기기 출력 상태 전환</button><button onClick={()=>setShow(s=>!s)}>앱 열기·닫기</button>
 <p role="status">복원 세션: {client.restoredSession||'없음'} · 위치 {client.state?.position??0} · 반복 {client.state?.repeat_mode} · 셔플 {String(client.state?.shuffled)} · 명령 {commands.join(',')||'없음'}</p>
 <button disabled={client.busy} onClick={()=>run(client.resumeCore)}>이어서 재생</button>{error&&<p role="alert">{error}</p>}
 <audio ref={client.audio}/><PlaybackQueue client={client} run={run}/>
 <button onClick={()=>{rootStatus='accessible';}}>합성 폴더 복귀</button>
 <button onClick={()=>{delayDiagnostics=true;}}>다음 진단 지연</button>
 <button onClick={()=>{catalogStatus='complete';delayDiagnostics=false;setJob('complete');setScannedAt(new Date().toISOString());}}>합성 스캔 완료</button>
 <LibraryStorage api={api} admin busy={false} navidromeConfigured={false} scanSettings={null} libraries={[{id:'fixture',name:'음악 저장소',status:scannedAt?'complete':'unavailable',path:'/srv/music',last_scan:scannedAt,scan_report:{}}]} scanJobs={[{id:'job',library_id:'fixture',status:job,progress:job==='failed'?{message:'음악 폴더의 연결을 확인하세요. 누락 판정은 보류했습니다.'}:{},error:null}]} scan={()=>setJob('running')} add={()=>{}} link={()=>{}}/>
 </main>}
createRoot(document.getElementById('root')!).render(<Fixture/>);
