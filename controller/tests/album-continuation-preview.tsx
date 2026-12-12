import {createRoot} from 'react-dom/client';import AlbumContinuation from '../src/playback/AlbumContinuation';import type {PlaybackClient} from '../src/playback/usePlayback';import '../src/style.css';
const calls:unknown[]=[];Object.assign(window,{albumContinuationCalls:calls});
const client={state:{id:'session',repeat_mode:'off',shuffled:false},busy:false,replace:async(source:unknown)=>{calls.push(source);},automaticRecommendation:async(enabled:boolean)=>{calls.push(enabled);}} as unknown as PlaybackClient;
createRoot(document.getElementById('root')!).render(<main style={{padding:20,maxWidth:700}}><h2>예시 앨범</h2><AlbumContinuation client={client} albumId="album" disabled={false} run={work=>void work()}/></main>);
