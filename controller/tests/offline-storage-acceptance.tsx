import {createRoot} from 'react-dom/client';
import PlayerOfflineView from '../src/PlayerOfflineView';
import {createDirectApi} from '../src/api/directApi';
import {SubsonicProvider} from '../src/api/musicProvider';
import {restoreConnectionToken} from '../src/connectionBridge';
import {usePlayback} from '../src/playback/usePlayback';
import {formatStorageSize} from '../src/offlineStorageSize';
import '../src/style.css';

const scope='synthetic-offline-storage-browser';
// Establish Direct mode via the normal connection bootstrap. Remove the
// configuration-only bridge so all media uses the real browser storage path.
window.MusicCoreHost={request:async<T,>(action:string)=>{
  if(action==='context')return {id:scope,name:'Synthetic source',url:location.origin,kind:'subsonic'} as T;
  if(action==='credential')return {token:''} as T;
  throw Error('Unexpected connection bootstrap call');
}};
await restoreConnectionToken();
delete window.MusicCoreHost;
localStorage.setItem('music-core.volume','0');

const target=new URL(new URLSearchParams(location.search).get('source')??'');
if(target.hostname!=='127.0.0.1'||target.protocol!=='http:')throw Error('Expected a loopback fixture');
class LoopbackProvider extends SubsonicProvider {
  stream(id:string,download=false){return new URL(super.stream(id,download),target).href;}
}
const provider=new LoopbackProvider(scope,async(endpoint,parameters,signal)=>{
  const response=await fetch('/__offline_source/'+endpoint,{
    method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(parameters),signal,
  });
  if(!response.ok)throw Object.assign(Error('Synthetic music source unavailable'),{status:response.status});
  return response.json();
});
const api=createDirectApi(provider);
const errors:string[]=[];
const onError=(message:string)=>errors.push(message);
const offline=(body?:Record<string,unknown>)=>api('/player/offline',body?'POST':'GET',body);
// Read the blob store independently of the accounting index so an orphaned
// blob cannot pass the reclaimed-byte check.
const savedMedia=async()=>Promise.all((await provider.store.scoped<Blob>('media')).map(async blob=>{
  const digest=await crypto.subtle.digest('SHA-256',await blob.arrayBuffer());
  const sha256=Array.from(new Uint8Array(digest),byte=>byte.toString(16).padStart(2,'0')).join('');
  return {bytes:blob.size,sha256};
}));
Object.assign(window,{offlineStorageAcceptance:{offline,savedMedia,formatStorageSize,errors,current:()=>api('/playback/current')}});

function Fixture(){
  const playback=usePlayback(api,true,onError,'',true,scope);
  return <main className="offline-storage-acceptance">
    <audio muted ref={playback.audio}/>
    <PlayerOfflineView api={api} playback={playback}/>
  </main>;
}
createRoot(document.getElementById('root')!).render(<Fixture/>);
