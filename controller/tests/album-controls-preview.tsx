import {useRef, useState} from 'react';
import {createRoot} from 'react-dom/client';
import AlbumTrackPreview from '../src/AlbumTrackPreview';
import InlinePreferences from '../src/InlinePreferences';
import {TrackPreferences} from '../src/TrackExtras';
import type {Album} from '../src/AlbumBrowser';
import type {Api} from '../src/playback/types';
import type {PlaybackClient} from '../src/playback/usePlayback';
import '../src/style.css';
import '../src/playback/nowPlaying.css';

const count = Number(new URLSearchParams(location.search).get('count')) || 3;
const album = {id:'sample', title:"Jojo’s Bizarre Adventure Part IV: Diamond is Unbreakable — Great Days — UNITS Ver.", artists:['David Productions'], count, cover_id:'sample'} as Album;
const tracks = Array.from({length:count},(_,i)=>({id:`song-${i+1}`,available:true,metadata:{title:`Great Days — ${i+1}${i===1 ? ' / Instrumental / '+ 'LongTitle'.repeat(25) : ''}`,disc_number:2,track_number:i+1,duration:241}}));
let stored = {favorite:false,rating:0,version:1};
const api:Api = async <T,>(path:string,method?:string,body?:any)=>{
  if (path.includes('/preferences')) {
    if (method==='PATCH') stored={...stored,...body,version:stored.version+1};
    return {...stored} as T;
  }
  const params = new URLSearchParams(path.split('?')[1]), offset=Number(params.get('offset')||0);
  return {id:album.id,total:count,items:tracks.slice(offset,offset+100),offset,unavailable_count:0,revision:'fixture'} as T;
};
const original = window.fetch.bind(window);
window.fetch = (input,init)=>String(input).includes('/artwork') ? original('/tests/player-cover.png') : original(input,init);
const calls:any[]=[];
Object.assign(window,{controlCalls:calls});
const playback = {busy:false,act:async(action:string,values:any)=>{calls.push({action,...values});},replace:async(source:any)=>{calls.push({action:'replace',source});}} as unknown as PlaybackClient;
function Preview() {
  const anchor = useRef<HTMLButtonElement>(null), [open,setOpen]=useState(false), [value,setValue]=useState(stored);
  return <main style={{padding:'24px',maxWidth:'100%'}}>
    <button ref={anchor} onClick={()=>setOpen(true)} style={{width:220,height:220,backgroundImage:'url(/tests/player-cover.png)',backgroundSize:'cover',marginBottom:16}} aria-label="곡 선택 열기"/>
    <p>앨범 평점</p><InlinePreferences api={api} path="/album/preferences" label="앨범" value={value} changed={setValue} alwaysVisible/>
    <p>현재 곡 평점</p><TrackPreferences api={api} assetId="sample"/>
    {open && <AlbumTrackPreview api={api} album={album} playback={playback} anchor={anchor.current} close={()=>setOpen(false)} open={()=>calls.push({action:'open'})}/>}
  </main>;
}
createRoot(document.getElementById('preview')!).render(<Preview/>);
