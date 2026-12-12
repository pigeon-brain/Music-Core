import React from 'react';
import {createRoot} from 'react-dom/client';
import ScanRetryControl from '../src/ScanRetryControl';
import type {ScanJob} from '../src/types';
import '../src/style.css';
import '../src/libraryDiagnostics.css';
const job:ScanJob={id:'failed-job',library_id:'library',status:'failed',progress:{},error:null,operation:{kind:'folder',folder_path:'Compilation/CD2'},retry:{eligible:true}};
const state={mode:'normal',calls:[] as {path:string;method:string;body:unknown}[],submitted:[] as ScanJob[]};
const api=async(path:string,method='GET',body?:unknown)=>{
 state.calls.push({path,method,body});
 if(state.mode==='late'&&method==='POST')await new Promise<void>(resolve=>Object.assign(window,{releaseRetry:resolve}));
 if(state.mode==='conflict'&&method==='POST')throw Object.assign(new Error('upstream-sensitive-detail'),{status:409});
 if(method==='GET'&&path.endsWith('/failed-job'))return {...job,retry:{eligible:false,reason:'already_retried'},retry_job_id:'child-job'};
 return {...job,id:'child-job',status:'queued',retry:undefined,retry_of:'failed-job'};
};
const root=createRoot(document.getElementById('root')!);
function render(value=job){root.render(<main data-job={value.id} style={{maxWidth:720,padding:20,margin:'20px auto'}}><ScanRetryControl key={value.id} api={api as never} job={value} disabled={false} submitted={value=>state.submitted.push(value)}/></main>);}
render();Object.assign(window,{retryFixture:state,retryRender:(mode:string)=>{state.mode='normal';render(mode==='root'?{...job,id:'root-job',operation:{kind:'root_apply'},retry:{eligible:false,reason:'root_verification_required'}}:mode==='legacy'?{...job,id:'legacy-job',operation:undefined,retry:{eligible:false,reason:'legacy_scope_unknown'}}:mode==='new'?{...job,id:'new-job'}:job);}});
