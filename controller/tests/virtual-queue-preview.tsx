import React,{useState} from 'react';
import {createRoot} from 'react-dom/client';
import QueuePanel from '../src/playback/QueuePanel';
import {ArtworkNetwork} from '../src/Artwork';
import type {PlaybackClient} from '../src/playback/usePlayback';
import {assertQueueGuard} from '../src/playback/queueMove';
import '../src/style.css';
const initial=Array.from({length:10000},(_,i)=>({id:`entry-${i}`,asset_id:'duplicate-song',provider_id:'',origin:{kind:'manual'},track:{id:'duplicate-song',available:true,metadata:{title:`테스트 곡 ${i}`,artist:['아티스트'],duration:180}}}));
const events:unknown[]=[];Object.assign(window,{queueEvents:events});
function Fixture(){
 const [queue,setQueue]=useState(initial),[version,setVersion]=useState(1),[undo,setUndo]=useState<typeof initial|null>(null);
 const state={id:'session',version,queue,queue_count:queue.length,current_entry_id:'entry-5000',device_offline:true};
 const client={state,busy:false,canUndo:!!undo,act:async(action:string,payload:{entry_id:string})=>{events.push({action,payload});if(action==='remove'){setUndo(queue);setQueue(queue.filter(e=>e.id!==payload.entry_id));setVersion(v=>v+1);}},move:async(move:{entry_id:string;before_entry_id:string|null},guard:{session:string;version:number})=>{assertQueueGuard(state,guard);events.push({action:'move',move,guard});setUndo(queue);const next=queue.filter(e=>e.id!==move.entry_id),entry=queue.find(e=>e.id===move.entry_id)!;const index=move.before_entry_id?next.findIndex(e=>e.id===move.before_entry_id):next.length;next.splice(index,0,entry);setQueue(next);setVersion(v=>v+1);},undo:async()=>{if(undo){setQueue(undo);setUndo(null);setVersion(v=>v+1);}}} as unknown as PlaybackClient;
 return <ArtworkNetwork.Provider value={false}><div className="shell"><QueuePanel client={client} close={()=>{}} run={work=>void work()}/></div></ArtworkNetwork.Provider>;
}
createRoot(document.getElementById('preview')!).render(<Fixture/>);
