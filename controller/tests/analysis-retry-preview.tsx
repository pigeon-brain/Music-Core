import {useEffect} from 'react';
import {createCoreApi} from '../src/api/client';
import AnalysisStatus from '../src/AnalysisStatus';
import {useState} from 'react';import {createRoot} from 'react-dom/client';import AnalysisRetry from '../src/AnalysisRetry';import type {Api} from '../src/playback/types';import '../src/style.css';import '../src/analysisStatus.css';
let receipt:Record<string,unknown>|null=null;const calls:unknown[]=[];Object.assign(window,{retryCalls:calls,resolveRetry:()=>{if(receipt)receipt.state='queued';}});
const api:Api=async(_path,method,body)=>{if(method==='POST'){calls.push(body);const mode=new URLSearchParams(location.search).get('mode');if(mode==='lost-before-intent')throw Error('private-provider-detail');receipt={...(body as object),state:mode==='lost'?'unconfirmed':mode==='reject'?'rejected':'queued',created_at:'2026-01-01T00:00:00Z'};if(mode==='lost')throw Error('private-provider-detail');}return {configured:true,scope:'engine',receipt} as never;};
function App(){const [version,setVersion]=useState('failure-one');return <main style={{padding:20,maxWidth:600}}><h2>AudioMuse 작업 상태</h2><button onClick={()=>setVersion('failure-two')}>새 실패 기록</button><AnalysisRetry api={api} failureVersion={version} onChanged={()=>{}}/></main>;}
const liveApi=createCoreApi({token:()=>sessionStorage.getItem('test-analysis-retry-token')??''});
function LiveApp(){
 const [status,setStatus]=useState<{admin:boolean;capabilities?:{discovery_analysis_retry?:boolean}}|null>(null);
 const [ready,setReady]=useState(false);
 useEffect(()=>{
  if(!ready)return;
  const abort=new AbortController();
  void liveApi<NonNullable<typeof status>>('/status','GET',undefined,{signal:abort.signal}).then(setStatus).catch(()=>{});
  return()=>abort.abort();
 },[ready]);
 return <main style={{padding:20,maxWidth:600}}>
  <button onClick={()=>setReady(true)}>테스트 연결</button>
  {status&&<output data-testid="core-role">{status.admin?'admin':'reader'}</output>}
  {status?.admin&&<AnalysisStatus api={liveApi} retryAvailable={status.capabilities?.discovery_analysis_retry===true}/>}
 </main>;
}
createRoot(document.getElementById('root')!).render(new URLSearchParams(location.search).has('live')?<LiveApp/>:<App/>);
