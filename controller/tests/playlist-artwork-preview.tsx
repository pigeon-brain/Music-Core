import {useState} from 'react';
import {createRoot} from 'react-dom/client';
import {ArtworkAuth,ArtworkUser} from '../src/Artwork';
import PlaylistArtwork from '../src/PlaylistArtwork';
import type {Api} from '../src/playback/types';
import type {Playlist} from '../src/types';
import '../src/style.css';

const make=(id:string,name:string,kind:Playlist['kind']='SMART'):Playlist=>({
 id,name,kind,rule:{kind:'condition',field:'genre',op:'eq',value:id},
 sort_by:'total_play_count',limit:37,version:1,entries:kind==='STATIC'?['static-first','static-second']:[],
});
const normal=[make('static','좋아하는 앨범','STATIC'),make('sort','자주 들은 곡'),make('empty','조건에 맞는 곡 없음'),make('denied','응답 실패')];
const deferred=['first','second','queued'].map(id=>make(id,id));
const distant=make('distant','아래 재생목록');
const stale=make('stale','계정 전환');
const calls:Array<{id:string;user:string;path:string;method:string|undefined;query:unknown;aborted:boolean}>=[];
const artwork:Array<string>=[];
const pending=new Map<string,()=>void>();
let running=0,peak=0;
const images=new Map<string,Uint8Array<ArrayBuffer>>();
const nativeFetch=window.fetch.bind(window);
window.fetch=async(input,options)=>{
 const url=String(input);
 if(!url.startsWith('/api/assets/'))return nativeFetch(input,options);
 const id=url.split('/')[3];
 artwork.push(id);
 if(!images.has(id)){
  const canvas=document.createElement('canvas');canvas.width=canvas.height=384;
  const ctx=canvas.getContext('2d')!;
  ctx.fillStyle=id==='static-first'?'#6753a1':'#317868';
  ctx.fillRect(0,0,384,384);
  ctx.fillStyle='#fff';ctx.font='48px sans-serif';ctx.textAlign='center';
  ctx.fillText(id==='static-first'?'Album':'Mix',192,207);
  images.set(id,Uint8Array.from(atob(canvas.toDataURL().split(',')[1]),c=>c.charCodeAt(0)));
 }
 return new Response(images.get(id),{headers:{'Content-Type':'image/png'}});
};

function buildApi(user:string):Api {
 return async<T,>(path,method,body,options)=>{
  const query=body as {rule:{value:string};descending:boolean;limit:number;include_unavailable:boolean};
  const id=query.rule.value;
  const call={id,user,path,method,query,aborted:false};
  calls.push(call);
  options?.signal?.addEventListener('abort',()=>{call.aborted=true;},{once:true});
  if(id==='denied')throw Object.assign(Error('Synthetic access error'),{status:403});
  if(deferred.some(list=>list.id===id)||id==='stale'){
   running++;peak=Math.max(peak,running);
   // Intentionally ignore the abort; a late result must still be discarded.
   await new Promise<void>(resolve=>pending.set(user+':'+id,resolve));
   running--;
  }
  const candidates=id==='empty'?[]:id==='sort'?
   [{id:'unavailable',available:false,plays:100},{id:'lower',available:true,plays:2},{id:'sorted-first',available:true,plays:8}]:
   [{id:user+'-'+id,available:true,plays:1}];
  const eligible=candidates.filter(row=>row.available||query.include_unavailable);
  if(query.descending)eligible.sort((a,b)=>b.plays-a.plays);
  return {items:eligible.slice(0,query.limit)} as T;
 };
}
const apis={alpha:buildApi('alpha'),beta:buildApi('beta'),alternate:buildApi('alternate')};
function Preview(){
 const [user,setUser]=useState<'alpha'|'beta'>('alpha'),[mode,setMode]=useState('normal'),[queued,setQueued]=useState(true),[reload,setReload]=useState(0),[alternate,setAlternate]=useState(false);
 const lists=mode==='deferred'?deferred.filter(list=>queued||list.id!=='queued'):mode==='stale'?[stale]:normal;
 Object.assign(window,{playlistArtworkTest:{calls,artwork,setMode,setUser,useAlternate:()=>setAlternate(true),reload:()=>setReload(n=>n+1),hideQueued:()=>setQueued(false),
  release:(key:string)=>{const resolve=pending.get(key);if(!resolve)throw Error('Missing fixture query');pending.delete(key);resolve();},
  pending:()=>[...pending.keys()],peak:()=>peak}});
 const card=(list:Playlist)=><button type="button" className="album-card" key={list.id} data-list={list.id}>
  <PlaylistArtwork api={alternate?apis.alternate:apis[user]} playlist={list} reload={reload}/>
  <strong>{list.name}</strong><span>{list.kind==='SMART'?'스마트 재생목록':`${list.entries.length}곡 · 재생목록`}</span>
 </button>;
 return <ArtworkUser.Provider value={user}><ArtworkAuth.Provider value={'fixture-'+user}>
  <main style={{maxWidth:1000,margin:'auto',padding:24}}><h1>재생목록</h1>
   <div className="album-grid playlist-grid">{lists.map(card)}</div>
   {mode==='normal'&&<div className="album-grid playlist-grid" style={{marginTop:2000}}>{card(distant)}</div>}
  </main>
 </ArtworkAuth.Provider></ArtworkUser.Provider>;
}
createRoot(document.getElementById('root')!).render(<Preview/>);
