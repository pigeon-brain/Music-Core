import {useState} from 'react';
import {createRoot} from 'react-dom/client';
import ArtistReview from '../src/ArtistReview';
import type {Api} from '../src/playback/types';
import '../src/style.css';
import '../src/artistBrowser.css';
const artists = [
 {id:'duet',name:'새벽정원 / 여름의 기록',names:['새벽정원 / 여름의 기록','새벽정원 feat. 여름의 기록'],reasons:['separator'],tracks:24,albums:3,manual_tracks:2,structured_tracks:18,evidence_tracks:4,musicbrainz_id:null},
 {id:'namesake',name:'Blue Hour',names:['Blue Hour'],reasons:['different_ids','unresolved'],tracks:12,albums:2,manual_tracks:0,structured_tracks:12,evidence_tracks:0,musicbrainz_id:'11111111-1111-4111-8111-111111111111'},
 {id:'long',name:'春のオーケストラ、青い空の合唱団、夜明けのアンサンブル、星をめぐる音楽家たち',names:['春のオーケストラ、青い空の合唱団、夜明けのアンサンブル、星をめぐる音楽家たち'],reasons:['separator'],tracks:138,albums:11,manual_tracks:0,structured_tracks:138,evidence_tracks:0,musicbrainz_id:null},
];
const api = (async(path: string) => {
 const params=new URLSearchParams(path.split('?')[1]),query=params.get('query')||'',reason=params.get('reason')||'';
 if(query==='error')throw new Error('일시적으로 연결할 수 없습니다. 연결 상태를 확인해 주세요.');
 const items=artists.filter(artist=>artist.name.toLowerCase().includes(query.toLowerCase())&&(!reason||artist.reasons.includes(reason)));
 return {items,total:items.length};
}) as Api;
function Preview(){const [opened,setOpened]=useState('');return <main style={{maxWidth:1120,margin:'auto',padding:'24px'}}><ArtistReview api={api} open={artist=>setOpened(artist.name)} close={()=>setOpened('전체 아티스트')}/><output aria-label="열린 아티스트">{opened}</output></main>;}
createRoot(document.getElementById('preview')!).render(<Preview/>);
