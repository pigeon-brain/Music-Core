import React from 'react';
import {createRoot} from 'react-dom/client';
import AnalysisStatus from '../src/AnalysisStatus';
import '../src/style.css';
const state={mode:'running',progress:42,calls:[] as string[]};
const api=async(_path:string,method='GET')=>{
 state.calls.push(method);const mode=state.mode;
 if(mode==='404')throw Object.assign(new Error('sensitive-provider-detail'),{status:404});
 if(mode==='late')await new Promise<void>(resolve=>Object.assign(window,{releaseAnalysisReply:resolve}));
 return {configured:true,provider:'audiomuse',scope:'engine',state:mode==='late'?'failed':mode,progress:state.progress,checked_at:'2026-01-01T12:00:00Z',reason:mode==='unknown'?'no_analysis_task':undefined};
};
const root=createRoot(document.getElementById('root')!);
function render(call=api){root.render(<main style={{maxWidth:760,margin:'24px auto',padding:16}}><AnalysisStatus api={call as never}/></main>);}
render();Object.assign(window,{analysisFixture:state,switchAnalysisConnection:()=>render(async()=>({configured:true,provider:'audiomuse',scope:'engine',state:'complete',checked_at:'2026-01-01T13:00:00Z'} as never))});
