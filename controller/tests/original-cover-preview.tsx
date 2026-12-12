import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import CoverLightbox from '../src/playback/CoverLightbox';
import Artwork,{ArtworkAuth,ArtworkUser} from '../src/Artwork';
import AlbumCover from '../src/AlbumCover';
import {createCoreApi} from '../src/api/client';
import '../src/style.css';
import '../src/playback/nowPlaying.css';
const gallery=new URLSearchParams(location.search).has('gallery');
const large=new URLSearchParams(location.search).has('large');
const canvas=document.createElement('canvas');canvas.width=large?6000:gallery?3000:1600;canvas.height=large?5000:gallery?3000:1100;
const context=canvas.getContext('2d')!;context.fillStyle='#334c6c';context.fillRect(0,0,canvas.width,canvas.height);context.fillStyle='#fff';context.font='80px sans-serif';context.fillText(`Original ${canvas.width} × ${canvas.height}`,100,550);
const original=await new Promise<Blob>(resolve=>canvas.toBlob(blob=>resolve(blob!),large?'image/jpeg':'image/png'));
const small=document.createElement('canvas');small.width=384;small.height=384;small.getContext('2d')!.drawImage(canvas,0,0,384,384);
const thumbnail=await new Promise<Blob>(resolve=>small.toBlob(blob=>resolve(blob!),'image/png'));
if(large){canvas.width=0;canvas.height=0;}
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
  if(url.searchParams.get('size')==='384')return new Response(thumbnail);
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
  {gallery?<main style={{padding:24}}><h1>커버 원본 확인</h1><div style={{width:160}}><Artwork assetId={asset} label="목록 썸네일"/></div><AlbumCover api={api} assetId={asset} label="검증 앨범"/></main>:<>
  <button id="open" onClick={()=>setOpen(true)}>앨범 커버 열기</button>
  {open&&<CoverLightbox api={api} assetId={asset} label="원본 커버" close={()=>setOpen(false)}/>}
  </>}
 </ArtworkUser.Provider></ArtworkAuth.Provider>;
}
createRoot(document.getElementById('preview')!).render(<Preview/>);
