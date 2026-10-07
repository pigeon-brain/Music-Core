import {useState} from 'react';
import {createRoot} from 'react-dom/client';
import Artwork,{ArtworkAuth,ArtworkUser} from '../src/Artwork';
import {artworkCacheStats} from '../src/artworkCache';
const requests:{url:string;user:string}[]=[];
const canvas=document.createElement('canvas');canvas.width=384;canvas.height=384;
const ctx=canvas.getContext('2d')!;ctx.fillStyle='#6453ca';ctx.fillRect(0,0,384,384);
ctx.fillStyle='#fff';ctx.font='42px sans-serif';ctx.fillText('Album cover',50,200);
const bytes=Uint8Array.from(atob(canvas.toDataURL().split(',')[1]),c=>c.charCodeAt(0));
const originalFetch=window.fetch.bind(window);
window.fetch=async(input,options)=>{
 const url=String(input);if(!url.startsWith('/api/assets/'))return originalFetch(input,options);
 requests.push({url,user:new Headers(options?.headers).get('X-Music-User')||''});
 await new Promise<void>((resolve,reject)=>{
  const abort=()=>{clearTimeout(timer);reject(new DOMException('Aborted','AbortError'));};
  const timer=setTimeout(()=>{options?.signal?.removeEventListener('abort',abort);resolve();},40);
  if(options?.signal?.aborted)abort();else options?.signal?.addEventListener('abort',abort,{once:true});
 });
 return url.includes('/missing/')?new Response(null,{status:204}):new Response(bytes,{headers:{'Content-Type':'image/png'}});
};
function Preview(){
 const [shown,setShown]=useState(true),[user,setUser]=useState('first');
 Object.assign(window,{coverScrollTest:{requests,stats:artworkCacheStats,setShown,setUser}});
 return <ArtworkAuth.Provider value="test-token"><ArtworkUser.Provider value={user}>
 <style>{`body{margin:0}#grid{display:grid;grid-template-columns:repeat(4,180px);gap:50px 25px;padding:20px;width:800px}.artwork{display:block;width:180px;height:180px;background:#eceaf5}.artwork img{width:100%;height:100%}.artwork svg{width:100%;height:100%}`}</style>
 {shown&&<div id="grid">{Array.from({length:80},(_,i)=><div key={i} data-album={i}><Artwork assetId={String(i)} label={`Cover ${i}`}/></div>)}<Artwork assetId="missing"/><Artwork/></div>}
 </ArtworkUser.Provider></ArtworkAuth.Provider>;
}
createRoot(document.getElementById('root')!).render(<Preview/>);
