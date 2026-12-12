import React from 'react';
import {createRoot} from 'react-dom/client';
import LibraryDiagnostics from '../src/LibraryDiagnostics';
import '../src/style.css';
import '../src/settings.css';
const test={mode:'ready',requests:[] as string[]};
(window as any).impactTest=test;
const api=async(path:string,method='GET')=>{
 test.requests.push(method);
 return {root_status:test.mode.startsWith('check_')?test.mode:'accessible',catalog_status:'complete',checked_at:'2026-01-01T00:00:00Z',available:250,missing:3,offset:0,limit:50,
  missing_impact:{basis:'last_scan',status:test.mode==='ready'?'ready':'unavailable',reason:test.mode,favorite_recordings:2,favorite_recordings_with_available_copy:1,playlist_entries:4,playlists:2},
  items:[{id:'missing-one',title:'봄의 첫 노래',path:'Sample album/01.flac',bytes:'123'},{id:'missing-two',title:'다시 듣는 오후',path:'Sample album/02.flac',bytes:'123'}]};
};
createRoot(document.getElementById('root')!).render(<main style={{maxWidth:680,margin:'24px auto',padding:16}}><h2>음악 폴더 확인</h2><LibraryDiagnostics api={api as any} id="fixture" scanning={false} actionBusy={false}/></main>);
