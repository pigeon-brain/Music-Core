import React from 'react';
import {createRoot} from 'react-dom/client';
const uid=(i:number)=>`00000000-0000-4000-8000-${String(i).padStart(12,'0')}`;
const stackFixture=new URLSearchParams(location.search).has('disc-stack');
const discCoverMissing=new URLSearchParams(location.search).has('missing-cover');
const longMetadata=new URLSearchParams(location.search).has('long-metadata');
const recommendationEnabled=new URLSearchParams(location.search).has('recommendation-enabled');
const creditIdentities=new URLSearchParams(location.search).has('credit-identities');
const directCredits=new URLSearchParams(location.search).has('direct-credits');
const creditArtists=[
 {name:'같은 이름',id:uid(800),musicbrainz_id:'11111111-1111-4111-8111-111111111111'},
 {name:'같은 이름',id:uid(801),musicbrainz_id:'22222222-2222-4222-8222-222222222222'},
];
const fixtureCredits=[
 {...creditArtists[0],role:'primary'},{...creditArtists[1],role:'featured'},
 {...creditArtists[0],role:'lyricist'},{...creditArtists[1],role:'remixer'},
 {name:'합성 앨범 아티스트',id:uid(802),role:'album'},{name:'합성 지휘자',id:uid(803),role:'conductor'},
];
const longArtist='タイキシャトル (CV.大坪由佳)、グラスワンダー (CV.前田玲奈)、ヒシアマゾン (CV.巽悠衣子)、エルコンドルパサー (CV.高橋ミナミ)、シーキングザパール (CV.福原綾香) '.repeat(3);
const longTitle='A Walk in October — Live recording with the Music Core Ensemble / '+ 'UnbrokenTitle'.repeat(24);
const albums=Array.from({length:130},(_,i)=>({id:uid(i+1),title:`앨범 ${String(i+1).padStart(3,'0')}`,artists:[`아티스트 ${String(i+1).padStart(3,'0')}`],genres:[],year:2026,count:130,duration:26000,cover_id:uid(i+1),...(stackFixture?{disc_count:i<2?2:1,discs:(i<2?[1,2]:[1]).map(number=>({number,label:`CD ${number}`,count:i===1?(number===1?115:15):i===0?65:130,cover_id:uid(i+1)}))}:{})}));
const artists=albums.map(a=>({name:a.artists[0],tracks:130,albums:1,cover_id:a.id}));
const playlists=albums.map(a=>({id:a.id,name:`목록 ${a.title}`,kind:'STATIC',entries:[a.id],version:1}));
const tracks=albums.map(a=>({id:a.id,release_id:uid(999),available:true,metadata:{title:['Prelude','Blue Hour','A Walk in October','Night Train'][albums.indexOf(a)%4] + ` ${albums.indexOf(a)+1}`,artist:'Music Core Ensemble',album:'October Sessions',duration:180,track_number:albums.indexOf(a)+1,disc_number:1},user_tags:{},user_tags_version:1,path:'fixture',library_id:uid(900)}));
if(longMetadata)for(const track of tracks)Object.assign(track.metadata,{title:longTitle,artist:longArtist,artist_ids:[uid(800)],album:'October Sessions / '+ 'LongAlbumName'.repeat(18),album_artist:longArtist,album_artist_ids:[uid(800)],composer:'ComposerName'.repeat(40),genre:'Instrumental'.repeat(12),codec:'flac',sample_rate:96000,bit_depth:24,channels:2});
if(creditIdentities){
 Object.assign(tracks[2].metadata,{artist:['',...creditArtists.map(a=>a.name)],artist_ids:[uid(899),...creditArtists.map(a=>a.id)],artist_credits:fixtureCredits});
 Object.assign(tracks[3].metadata,{artist_credits:[{...creditArtists[1],role:'lyricist'}]});
}
const entry=(t:any)=>({id:'entry-'+t.id,asset_id:t.id,origin:{kind:'album',evaluated_at:''},track:t});
const previousBurst=new URLSearchParams(location.search).has('previous-burst');
const queueSize=Number(new URLSearchParams(location.search).get('queue-size'));
const sharedTrack={...tracks[0],metadata:{...tracks[0].metadata,title:'Ｓｏｎｇ 日本',artist:['Artist','協力'],album:'공통 앨범',album_artist:['검증 앨범 아티스트']}};
const queue=queueSize===1000||queueSize===20000?Array.from({length:queueSize},(_,i)=>{
 const track=i===1||i===queueSize-1?sharedTrack:{...tracks[0],id:uid(3000+i),metadata:{...tracks[0].metadata,title:`검증 곡 ${i+1}`,album:'공통 앨범'}};
 return {...entry(track),id:`occurrence-${i+1}`};
}):tracks.slice(0,32).map(entry);
const discTracks=Array.from({length:130},(_,i)=>({...tracks[0],id:uid(i+2000),release_id:uid(1),metadata:{...tracks[0].metadata,title:`디스크 곡 ${i+1}`,disc_number:i<65?1:2,track_number:i%65+1}}));
const tracksForDiscAlbum=(id:string)=>id===uid(2)?discTracks.map((t,i)=>({...t,release_id:id,metadata:{...t.metadata,disc_number:i<115?1:2,track_number:i<115?i+1:i-114}})):discTracks;
let state:any={id:uid(901),name:'검사',version:1,repeat_mode:'off',shuffled:false,queue,queue_count:queue.length,auto_dj:{enabled:recommendationEnabled},current:queue[2],current_entry_id:queue[2].id,playback_id:uid(902),transport_revision:1,seek_revision:1,desired_state:'paused',desired_position:0,observed_state:'paused',position:0,reported_at:null,reported_sequence:0,reported_error:null,output:{id:'remote',label:'검사 출력',generation:0,connected:true,expires_at:9999999999},server_time:0,updated_at:''};
if(previousBurst){state.position=state.desired_position=30;}
const original=window.fetch.bind(window);
const albumPreferences=new Map<string,{favorite:boolean;rating:number;version:number}>();
window.fetch=async(input,init)=>{
 const url=new URL(String(input),location.href),path=url.pathname.slice(4),params=url.searchParams;
 if(url.pathname==='/player-cover.svg')return original(input,init);
 if(!url.pathname.startsWith('/api/'))return original(input,init);
 const body=typeof init?.body==='string'?JSON.parse(init.body):{};
 const page=(items:any[])=>({total:items.length,items:items.slice(Number(params.get('offset')||0),Number(params.get('offset')||0)+Number(params.get('limit')||100))});
 let value:any={};
 if(path==='/status')value={user_id:'fixture',admin:false,file_count:130,library_count:1,navidrome_configured:false,auth_mode:'local',
  capabilities:{artist_role_filter:creditIdentities&&!new URLSearchParams(location.search).has('legacy-core')}};
 else if(path==='/libraries')value=[{id:uid(900),name:'Fixture',status:'complete'}];
 else if(path==='/playlists')value=playlists;
 else if(/^\/browse\/albums\/[^/]+\/preferences$/.test(path)){
  const previous=albumPreferences.get(path)||{favorite:false,rating:0,version:1};
  value=init?.method==='PATCH'?{...previous,...body,version:previous.version+1}:previous;
  albumPreferences.set(path,value);
 }
 else if(path.startsWith('/browse/albums'))value=page(albums.filter(a=>(!params.get('artist')||a.artists.includes(params.get('artist')!))&&a.title.includes(params.get('query')||'')));
 else if(/^\/browse\/artists\/[^/]+$/.test(path)){
  const id=path.split('/').at(-1)!;
  (window as any).artistDetailRequests??=[];(window as any).artistDetailRequests.push(id);
  const credit=creditArtists.find(a=>a.id===id);
  value={id,name:creditIdentities&&credit?credit.name:longMetadata?longArtist:'Music Core Ensemble',albums:1,tracks:32,cover_id:uid(3),
   genres:['Instrumental'],aliases:[],years:[],formats:[],roles:Object.fromEntries(fixtureCredits.filter(c=>c.id===id).map(c=>[c.role,1])),collaborators:[],
   info:{biography:'A chamber ensemble recording original instrumental music. Artist profiles describe the artist, while credits identify participants and their roles on this recording.',country:'Japan'}};
 }
 else if(path.startsWith('/browse/artists'))value=page(artists.filter(a=>a.name.includes(params.get('query')||'')));
 else if(path==='/catalog/query'){
  let rows=stackFixture&&body.release_id?tracksForDiscAlbum(body.release_id):body.asset_ids?tracks.filter(t=>body.asset_ids.includes(t.id)):body.release_id?tracks.slice(0,32):tracks;
  if(creditIdentities&&body.artist_id){
   (window as any).artistTrackRequests??=[];
   (window as any).artistTrackRequests.push({id:body.artist_id,role:body.artist_role});
   rows=rows.filter(track=>('artist_credits' in track.metadata)
    && (track.metadata.artist_credits as typeof fixtureCredits).some(c=>c.id===body.artist_id&&(!body.artist_role||c.role===body.artist_role)));
  }
  value={total:rows.length,items:rows.slice(body.offset||0,(body.offset||0)+(body.limit||100))};
 }
 else if(/^\/assets\/[^/]+\/artists$/.test(path)){
  const recording='https://musicbrainz.org/recording/11111111-1111-4111-8111-111111111111';
  const sources=['artists_tag','split_tag','musicbrainz','identified_name','composer_tag','manual'];
  value={version:0,manual:false,artist_credits:fixtureCredits.map((credit,i)=>({...credit,source:sources[i]})),artist_credit_issues:[],
   artist_display:['원본 파일에 기록한 참여자 표기'],album_artist_display:['원본 파일에 기록한 앨범 아티스트'],
   artist_evidence:{source_urls:[recording,recording,'https://musicbrainz.org.example.org/recording/other']}};
 }
 else if(path.startsWith('/browse/collections/album/')){(window as any).albumRequests=((window as any).albumRequests||0)+1;
 const delay=(window as any).discDelay||0,fail=(window as any).discError;
 if(delay)await new Promise(resolve=>setTimeout(resolve,delay));
 if(fail)return Response.json({detail:'디스크 요청 실패'},{status:500});
 const id=path.split('/').at(-1)!,disc=Number(params.get('disc_number'));
 const ordered=stackFixture?tracksForDiscAlbum(id).slice(discCoverMissing?3:0):tracks.slice(0,32);
 const rows=disc>0?ordered.filter(t=>t.metadata.disc_number===disc):ordered;
 value={...page(rows),...(disc>0?{disc_number:disc}:{}),id:stackFixture?id:uid(999),name:stackFixture?'앨범 001':'October Sessions',revision:'a'.repeat(64),unavailable_count:0,offset:Number(params.get('offset')||0)};}
 else if(path.match(/^\/playlists\/[^/]+\/items$/))value={total:tracks.length,items:tracks};
 else if(path==='/playback/sessions')value=[{id:state.id,name:state.name,version:state.version}];
 else if(path.endsWith('/commands')){(window as any).lastCommand=body;
 if(previousBurst){
  const log=(window as any).previousBurstCommands??=[];
  log.push(body.action);
  await new Promise(resolve=>setTimeout(resolve,200));
  if(body.expected_version!==state.version)return Response.json({detail:'stale version'},{status:409});
  if(body.action==='previous'){
   const index=queue.findIndex(row=>row.id===state.current_entry_id);
   const current=queue[Math.max(0,index-1)];
   state={...state,current,current_entry_id:current.id,position:0,desired_position:0};
  }
 }
if((window as any).albumConflict && body.source?.collection){(window as any).albumConflict=false;return Response.json({detail:'목록이 변경됐습니다. 다시 여세요.'},{status:409});}
 if(body.source?.collection){state={...state,current:entry(tracks[body.start_index]),current_entry_id:entry(tracks[body.start_index]).id};}
 if(body.action==='next'){const i=tracks.findIndex(t=>t.id===state.current.asset_id);state={...state,current:entry(tracks[i+1]),current_entry_id:entry(tracks[i+1]).id};}
 if(body.action==='seek')state={...state,position:body.position,desired_position:body.position,seek_revision:state.seek_revision+1};
 if(queueSize&&body.action==='select'){
  const current=state.queue.find((row:typeof queue[number])=>row.id===body.entry_id);
  if(current)state={...state,current,current_entry_id:current.id};
 }
 if(queueSize&&body.action==='remove'){
  const remaining=state.queue.filter((row:typeof queue[number])=>row.id!==body.entry_id);
  state={...state,queue:remaining,queue_count:remaining.length};
 }
 state={...state,version:state.version+1};value={session:state,receipt:{},duplicate:false};}
 else if(path==='/playback/current'||path.startsWith('/playback/sessions/'))value=state;
 else if(path.endsWith('/artwork')){if(discCoverMissing)return new Response(null,{status:204});(window as any).artworkRequests=((window as any).artworkRequests||0)+1;return new Response(await (await original('/tests/player-cover.png')).blob(),{headers:{'Content-Type':'image/png'}});}
 else if(path.includes('lyrics')){
  (window as any).lyricsRequests=((window as any).lyricsRequests||0)+1;
  if((window as any).lyricsError)return Response.json({detail:'가사를 읽을 수 없습니다.'},{status:500});
  value='lyricsPayload' in window ? window.lyricsPayload : (window as any).plainLyrics
   ? {lines:[],text:Array.from({length:9},(_,i)=>`문단 ${i+1}\n두 번째 줄`).join('\n\n'),source:'sidecar',synced:false}
   : {lines:Array.from({length:12},(_,i)=>({time:i*10,text:`가사 ${i+1}`})),text:'가사',source:'sidecar',synced:true};
 }
 else if(path.includes('preferences')){value={favorite:false,rating:3,version:1,overrides:{},...body};if(init?.method==='PATCH')(window as any).lastPreferencePatch=body;}
 return Response.json(value);
};
const root=createRoot(document.getElementById('preview')!);
if(directCredits){
 const [{default:ArtistCredits},{songTrack}]=await Promise.all([import('../src/ArtistCredits'),import('../src/api/musicProvider')]);
 const track=songTrack({id:uid(3),title:'직접 연결 합성곡',artists:creditArtists,
  contributors:[{role:'conductor',artist:{id:uid(803),name:'합성 지휘자'}}]});
 root.render(<ArtistCredits api={async()=>{throw Error('직접 연결에서 Core 참여자 API를 호출했습니다.');}}
  assetId={track.id} admin={false} metadata={track.metadata} open={artist=>{(window as any).selectedCredit=artist.id;}} changed={()=>{}}/>);
}else{
 const {App}=await import('../src/main');
 root.render(<App/>);
}
