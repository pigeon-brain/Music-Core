import {useState} from 'react';
import {createRoot} from 'react-dom/client';
import Artwork from '../src/Artwork';
import StateImport from '../src/StateImport';
import {SourceChooser} from '../src/sourceCatalog';
import PlaybackSettings from '../src/PlaybackSettings';
import StreamSettings from '../src/playback/StreamSettings';
import '../src/connections.css';
import type {Api} from '../src/playback/types';
import '../src/style.css';
import '../src/settings.css';

const calls:Record<string,number>={};
let recovered=false;
const canvas=document.createElement('canvas');canvas.width=384;canvas.height=384;
canvas.getContext('2d')!.fillRect(0,0,384,384);
const bytes=Uint8Array.from(atob(canvas.toDataURL().split(',')[1]),c=>c.charCodeAt(0));
const originalFetch=window.fetch.bind(window);
window.fetch=async(input,options)=>{
  const url=String(input);if(!url.startsWith('/api/assets/'))return originalFetch(input,options);
  const id=url.split('/')[3];calls[id]=(calls[id]||0)+1;
  if(id==='network'&&calls[id]===1)throw new TypeError('Temporary offline');
  if(id==='temporary'&&calls[id]<=2||id==='permanent'&&!recovered||id==='cancelled')return new Response(null,{status:503});
  if(id==='missing')return new Response(null,{status:204});
  if(id==='denied')return new Response(null,{status:403});
  if(id==='decode'&&calls[id]===1)return new Response('broken PNG',{headers:{'Content-Type':'image/png'}});
  return new Response(bytes,{headers:{'Content-Type':'image/png'}});
};
const api:Api=async<T,>(path:string)=>{
  const value=path==='/libraries'?[{id:'library',kind:'local',name:'Long music library name for a narrow screen'}]:path==='/import-options'?{admin:true,navidrome_configured:false,navidrome_url:''}:path.startsWith('/stream-settings/')?{version:1,preferences:{mode:'auto',network_mode:'auto',metered_kbps:192,unmetered_kbps:0,bluetooth_kbps:256,custom_kbps:320}}:path==='/imports/status'?{items:[{service:'musicbee',library_id:'library',imported_at:'2026-10-09T12:34:56Z',applied:123456,skipped:12345}]}:{};
  return value as T;
};
function Preview(){
  const [shown,setShown]=useState(true);
  Object.assign(window,{artworkRecoveryTest:{calls,setShown,recover:()=>{recovered=true;window.dispatchEvent(new Event('online'));}}});
  return <><style>{`body{padding:16px}.test-covers{display:flex;flex-wrap:wrap;gap:8px;margin-bottom:24px}.test-covers .artwork{width:48px;height:48px}.settings-page{max-width:800px}`}</style>
    <div className="test-covers">{['temporary','network','decode','missing','denied','permanent'].map(id=><div key={id} data-cover={id}><Artwork assetId={id}/></div>)}{shown&&<div data-cover="cancelled"><Artwork assetId="cancelled"/></div>}</div>
    <div className="settings-page"><StateImport api={api}/><SourceChooser choose={()=>{}} busy={false}/><PlaybackSettings/><StreamSettings api={api} profileId="test"/></div>
  </>;
}
createRoot(document.getElementById('root')!).render(<Preview/>);
