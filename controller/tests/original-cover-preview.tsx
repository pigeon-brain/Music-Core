import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import CoverLightbox from '../src/playback/CoverLightbox';
import {ArtworkAuth,ArtworkUser} from '../src/Artwork';
import {createCoreApi} from '../src/api/client';
import '../src/style.css';
import '../src/playback/nowPlaying.css';
const canvas=document.createElement('canvas');canvas.width=1600;canvas.height=1100;
const context=canvas.getContext('2d')!;context.fillStyle='#334c6c';context.fillRect(0,0,1600,1100);context.fillStyle='#fff';context.font='80px sans-serif';context.fillText('Original 1600 × 1100',100,550);
const original=await new Promise<Blob>(resolve=>canvas.toBlob(blob=>resolve(blob!),'image/png'));
const test:any={requests:[],created:[],revoked:[],pending:[],mode:'ready'};(window as any).originalCoverTest=test;
const create=URL.createObjectURL.bind(URL),revoke=URL.revokeObjectURL.bind(URL);
URL.createObjectURL=blob=>{const url=create(blob);test.created.push(url);return url;};
URL.revokeObjectURL=url=>{test.revoked.push(url);revoke(url);};
const transport=window.fetch.bind(window);
window.fetch=async(input,init)=>{
 const url=new URL(String(input),location.href);
 if(!url.pathname.startsWith('/api/'))return transport(input,init);
 if(url.pathname.endsWith('/artwork')){
  test.requests.push({url:url.pathname+url.search,cache:init?.cache,signal:init?.signal,user:new Headers(init?.headers).get('X-Music-User')});
  if(test.mode==='pending')return new Promise(resolve=>test.pending.push(()=>resolve(new Response(original))));
  if(test.mode==='error')return new Response(null,{status:503});
  return new Response(original);
 }
 if(url.pathname.endsWith('/artwork-state'))return Response.json({hidden:false,version:1});
 if(url.pathname.endsWith('/album-identity'))return Response.json({release_id:'album'});
 return Response.json({favorite:false,rating:3,version:1});
};
const api=createCoreApi();
function Preview(){
 const [open,setOpen]=useState(false),[asset,setAsset]=useState('first'),[user,setUser]=useState('viewer');
 Object.assign(test,{setAsset,setUser});
 return <ArtworkAuth.Provider value="fixture-token"><ArtworkUser.Provider value={user}>
  <button id="open" onClick={()=>setOpen(true)}>앨범 커버 열기</button>
  {open&&<CoverLightbox api={api} assetId={asset} label="원본 커버" close={()=>setOpen(false)}/>}
 </ArtworkUser.Provider></ArtworkAuth.Provider>;
}
createRoot(document.getElementById('preview')!).render(<Preview/>);
