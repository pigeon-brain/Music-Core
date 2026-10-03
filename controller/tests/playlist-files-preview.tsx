import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import PlaylistFiles from '../src/PlaylistFiles';
import {createCoreApi} from '../src/api/client';
import type {Playlist,Library} from '../src/types';
import '../src/style.css';

const libraries=[{id:'library',name:'음악',path:null,status:'complete',last_scan:null,scan_report:null}] as Library[];
const assets={a:{id:'a',library_id:'library',path:'Artist/夜.flac',title:'밤',available:true},b:{id:'b',library_id:'library',path:'Artist/낮.flac',title:'낮',available:false}};
let large=false,lost=true,receipt:Playlist|null=null,received='',saved='';
window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){const c=JSON.parse(raw);let result:unknown;
  if(c.action==='capabilities')result={documents:true};
  else if(c.action==='document-open')result={name:'MusicBee.m3u',content_base64:btoa('fixture')};
  else if(c.action==='document-save'){saved=c.body.text;result={saved:true};}
  else if(c.action==='cancel-document')return;
  else throw new Error('Unexpected fixture action');
  queueMicrotask(()=>this.onmessage?.({data:JSON.stringify({id:c.id,result})}));
}};
const api=createCoreApi({transport:async(input,init)=>{
  const path=String(input),body=JSON.parse(init?.body as string||'{}');
  if(path.endsWith('/playlist-files/preview')){
    const rows=[{line:1,source:'D:/Music/Artist/夜.flac',label:'밤',status:'matched',match:'exact',candidates:['a'],candidate_count:1},
      {line:2,source:'D:/Music/Artist/낮.flac',label:'낮',status:'unavailable',match:'exact',candidates:['b'],candidate_count:1},
      {line:3,source:'D:/Music/unknown.flac',label:'누락',status:'missing',match:null,candidates:[],candidate_count:0},
      {line:4,source:'D:/Music/Artist/夜.flac',label:'밤',status:'matched',match:'exact',candidates:['a'],candidate_count:1}];
    const items=large?Array.from({length:5000},(_,i)=>({...rows[0],line:i+1})):rows;
    return Response.json({name:'MusicBee 가져오기',encoding:'utf-8',revision:'f'.repeat(64),total:items.length,matched:large?5000:2,unavailable:large?0:1,items,assets});
  }
  if(path.endsWith('/catalog/query')){
    const wait=body.query==='늦음'?1200:20;await new Promise(r=>setTimeout(r,wait));
    return Response.json({items:[{...assets.a,user_tags:{},user_tags_version:0,metadata:{title:body.query==='늦음'?'늦은 응답':'밤',artist:['Artist']}}]});
  }
  if(path.endsWith('/playlist-files/import')){
    if(receipt&&received!==JSON.stringify(body))throw new Error('Different retry body');
    received=JSON.stringify(body);receipt={id:body.playlist_id,name:body.name,entries:body.choices.filter(Boolean),kind:'STATIC',version:1,rule:null,sort_by:'title',limit:100};
    if(lost){lost=false;throw new Error('예제: 저장됐지만 응답 유실');}
    return Response.json(receipt);
  }
  if(path.endsWith('/export-m3u'))return Response.json({filename:'MusicBee.m3u8',text:'#EXTM3U\r\n'+(receipt?.entries||[]).map(id=>'./'+assets[id as keyof typeof assets].path+'\r\n').join(''),total:receipt?.entries.length||0,unavailable:1,kind:'STATIC'});
  throw new Error(path);
}});
function Fixture(){const [playlist,setPlaylist]=useState<Playlist|null>(null),[epoch,setEpoch]=useState(0),[result,setResult]=useState(''),[narrow,setNarrow]=useState(false);
  return <main className="offline-standalone" style={narrow?{width:390,maxWidth:'100%',margin:'auto',padding:10}:undefined}>
    <p>PC 검사 예제 · 실제 Core/파일 전송 없음</p><div className="row"><button onClick={()=>{large=true;receipt=null;received='';setPlaylist(null);setEpoch(v=>v+1);}}>5,000항목 예제</button><button onClick={()=>setNarrow(!narrow)}>390px 화면</button><button onClick={()=>setResult(saved)}>저장된 파일 내용 확인</button></div>
    <output style={{whiteSpace:'pre-wrap'}}>{result}</output>
    <PlaylistFiles key={epoch} api={api} libraries={libraries} userId="fixture" playlist={playlist} close={()=>{setPlaylist(null);setEpoch(v=>v+1);}} saved={p=>{setResult(`저장 결과: ${p.entries.join(',')} · 같은 요청 재전송 확인`);setPlaylist(p);setEpoch(v=>v+1);}}/>
  </main>;
}
createRoot(document.getElementById('root')!).render(<Fixture/>);
