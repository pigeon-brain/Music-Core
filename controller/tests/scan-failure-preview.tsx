import React from 'react';
import {createRoot} from 'react-dom/client';
import LibraryStorage from '../src/LibraryStorage';
import '../src/style.css';
import '../src/settings.css';
const root=createRoot(document.getElementById('root')!);
function render(code='authentication'){
 root.render(<main style={{maxWidth:780,margin:'24px auto',padding:16}}><LibraryStorage libraries={[{id:'fixture',name:'음악 라이브러리',kind:'folder',status:'complete',path:null,last_scan:'2026-01-02T10:00:00Z',last_successful_scan:'2026-01-01T10:00:00Z',scan_report:{}}]} admin busy={false} scanSettings={null} navidromeConfigured={false} scan={()=>{}} add={()=>{}} link={()=>{}} scanJobs={[{id:'job',library_id:'fixture',status:'failed',progress:{stage:'reading',files_seen:12,files_read:4,error_count:1},error:'sensitive-upstream-detail',failure:{code}}]}/></main>);
}
render();Object.assign(window,{scanFailureFixture:render});
