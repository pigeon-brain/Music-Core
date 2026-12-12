import {createRoot} from 'react-dom/client';import TrackAnalysis from '../src/TrackAnalysis';import type {Api} from '../src/playback/types';import {createCoreApi} from '../src/api/client';import '../src/style.css';
const calls:unknown[]=[];Object.assign(window,{analysisCalls:calls});
const api:Api=async(_path,_method,body)=>{calls.push(body);return {provider:'audiomuse',scope:'tracks',checked_at:new Date().toISOString(),tracks:[{asset_id:'track',state:new URLSearchParams(location.search).get('state')||'analysis_data_present',revision_verified:false}]} as never;};
const params=new URLSearchParams(location.search);
const realApi=createCoreApi({token:()=>sessionStorage.getItem('test-track-analysis-token')??''});
createRoot(document.getElementById('root')!).render(<main style={{padding:20,maxWidth:500}}><h2>곡 정보</h2><TrackAnalysis api={params.has('live')?realApi:api} assetId={params.get('asset')??'track'}/></main>);
