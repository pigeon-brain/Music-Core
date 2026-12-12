import React from 'react';
import {createRoot} from 'react-dom/client';
import LibraryStorage from '../src/LibraryStorage';
import type {Library} from '../src/types';
import '../src/style.css';
import '../src/settings.css';
const root=createRoot(document.getElementById('root')!);
function render(status='paused',reason='failure_limit'){
 const auto_scan={status,reason,consecutive_failures:3,failure_limit:3,next_at:'2026-01-01T12:00:00Z'} as Library['auto_scan'];
 root.render(<main style={{maxWidth:780,margin:'24px auto',padding:16}}><LibraryStorage libraries={[{id:'fixture',name:'음악 라이브러리',kind:'folder',status:'complete',path:null,last_scan:null,scan_report:{},auto_scan}]} admin busy={false} scanSettings={{interval_seconds:300,scan_on_startup:true,schedule_error:null}} navidromeConfigured={false} scan={()=>{}} add={()=>{}} link={()=>{}} scanJobs={[]}/></main>);
}
render();Object.assign(window,{autoScanFixture:render});
