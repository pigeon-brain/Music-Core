import React from 'react';
import {createRoot} from 'react-dom/client';
const uid=(i:number)=>`00000000-0000-4000-8000-${String(i).padStart(12,'0')}`;
const albums=Array.from({length:130},(_,i)=>({id:uid(i+1),title:`앨범 ${String(i+1).padStart(3,'0')}`,artists:[`아티스트 ${String(i+1).padStart(3,'0')}`],genres:[],year:2026,count:130,duration:26000,cover_id:uid(i+1)}));
const artists=albums.map(a=>({name:a.artists[0],tracks:130,albums:1,cover_id:a.id}));
const playlists=albums.map(a=>({id:a.id,name:`목록 ${a.title}`,kind:'STATIC',entries:[a.id],version:1}));
const tracks=albums.map(a=>({id:a.id,available:true,metadata:{title:`곡 ${a.title}`,artist:a.artists,album:a.title,duration:180},user_tags:{},user_tags_version:1,path:'fixture',library_id:uid(900)}));
let state:any={id:uid(901),name:'검사',version:1,repeat_mode:'off',shuffled:false,queue:[],queue_count:0,current:null,current_entry_id:null,playback_id:uid(902),transport_revision:1,seek_revision:1,desired_state:'paused',desired_position:0,observed_state:'paused',position:0,reported_at:null,reported_sequence:0,reported_error:null,output:{id:null,label:null,generation:0,connected:false,expires_at:null},server_time:0,updated_at:''};
const original=window.fetch.bind(window);
window.fetch=async(input,init)=>{
 const url=new URL(String(input),location.href),path=url.pathname.slice(4),params=url.searchParams;
 if(!url.pathname.startsWith('/api/'))return original(input,init);
 const body=typeof init?.body==='string'?JSON.parse(init.body):{};
 const page=(items:any[])=>({total:items.length,items:items.slice(Number(params.get('offset')||0),Number(params.get('offset')||0)+Number(params.get('limit')||100))});
 let value:any={};
 if(path==='/status')value={user_id:'fixture',admin:false,file_count:130,library_count:1,navidrome_configured:false,auth_mode:'local'};
 else if(path==='/libraries')value=[{id:uid(900),name:'Fixture',status:'complete'}];
 else if(path==='/playlists')value=playlists;
 else if(path.startsWith('/browse/albums'))value=page(albums.filter(a=>(!params.get('artist')||a.artists.includes(params.get('artist')!))&&a.title.includes(params.get('query')||'')));
 else if(path.startsWith('/browse/artists'))value=page(artists.filter(a=>a.name.includes(params.get('query')||'')));
 else if(path==='/catalog/query')value={total:tracks.length,items:tracks.slice(body.offset||0,(body.offset||0)+(body.limit||100))};
 else if(path.match(/^\/playlists\/[^/]+\/items$/))value={total:tracks.length,items:tracks};
 else if(path==='/playback/sessions')value=[{id:state.id,name:state.name,version:state.version}];
 else if(path.endsWith('/commands')){(window as any).lastCommand=body;state={...state,version:state.version+1,queue_count:130,shuffled:true};value={session:state,receipt:{},duplicate:false};}
 else if(path==='/playback/current'||path.startsWith('/playback/sessions/'))value=state;
 else if(path.endsWith('/artwork')){(window as any).artworkRequests=((window as any).artworkRequests||0)+1;return new Response(Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jFz8AAAAASUVORK5CYII='),c=>c.charCodeAt(0)),{headers:{'Content-Type':'image/png'}});}
 else if(path.includes('lyrics'))value={lines:[],text:'',source:null};
 else if(path.includes('preferences'))value={favorite:false,rating:0,version:1};
 return Response.json(value);
};
const {App}=await import('../src/main');
createRoot(document.getElementById('preview')!).render(<App/>);
