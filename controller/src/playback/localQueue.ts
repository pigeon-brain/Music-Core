import type {Track} from '../types';
import type {PlaybackState,QueueEntry,ActionValues,Action} from './types';

/** Common player owns this queue; external servers never need a Core session. */
export class LocalQueue {
  state:PlaybackState;
  private original:string[]=[];
  constructor(readonly connection:string,private changed:(value:PlaybackState)=>void=()=>{}){
    this.state={id:connection,name:'이 기기의 큐',version:1,queue_version:1,repeat_mode:'off',shuffled:false,queue:[],queue_count:0,
      current:null,current_entry_id:null,playback_id:crypto.randomUUID(),transport_revision:1,seek_revision:1,desired_state:'stopped',
      desired_position:0,observed_state:'stopped',position:0,reported_at:null,reported_sequence:0,reported_error:null,
      output:{id:null,label:null,generation:0,connected:false,expires_at:null},server_time:Date.now()/1000,updated_at:new Date().toISOString()};
  }
  get originalOrder(){return [...this.original];}
  restore(value?:PlaybackState,original?:string[]){
    if(!value||value.id!==this.connection||!Array.isArray(value.queue))return;
    this.state={...value,desired_state:value.current_entry_id?'paused':'stopped',observed_state:'paused',output:{...value.output,id:null,connected:false},server_time:Date.now()/1000};
    this.original=original||value.queue.map(t=>t.id);
  }
  private publish(queue=false,newTrack=false){
    const s=this.state;
    this.state={...s,version:s.version+1,queue_version:s.queue_version!+(queue?1:0),
      current:!queue&&s.current?.id===s.current_entry_id?s.current:s.queue?.find(t=>t.id===s.current_entry_id)||null,queue_count:s.queue?.length||0,
      playback_id:newTrack?crypto.randomUUID():s.playback_id,server_time:Date.now()/1000,updated_at:new Date().toISOString()};
    this.changed(this.state);return this.state;
  }
  command(action:Action,values:ActionValues={},tracks:Track[]=[]){
    if(action==='replace'&&values.start_asset_id&&!tracks.some(t=>t.id===values.start_asset_id))throw Error('선택한 곡이 현재 검색·필터에 없습니다. 목록을 새로 불러오세요.');
    this.state={...this.state,output:{...this.state.output}};
    const s=this.state,queue=s.queue||[];let queueChanged=false,newTrack=false;
    if(['replace','append','insert_next'].includes(action)){
      const source=values.source;
      const album=source&&typeof source==='object'&&(('catalog' in source&&source.catalog?.kind==='album')||
        ('collection' in source&&source.collection?.kind==='album'));
      const kind=album?'album':'local',evaluated_at=new Date().toISOString();
      const make=(t:Track):QueueEntry=>({id:crypto.randomUUID(),asset_id:t.id,provider_id:t.provider_id||this.connection,
        origin:{kind,evaluated_at},track:{id:t.id,library_id:t.library_id,metadata:t.metadata,available:t.available}});
      const added=tracks.map(make);queueChanged=true;
      if(action==='replace'){
        s.queue=added;this.original=added.map(e=>e.id);if(values.random_start){this.shuffle(s.queue);s.shuffled=true;}
        const start=values.start_asset_id?s.queue.findIndex(e=>e.asset_id===values.start_asset_id):values.start_index||0;
        if(start<0)throw Error('선택한 곡이 현재 검색·필터에 없습니다. 목록을 새로 불러오세요.');
        s.current_entry_id=s.queue[values.random_start?0:start]?.id||null;
        if(s.shuffled&&!values.random_start){const current=s.queue.find(e=>e.id===s.current_entry_id);const rest=s.queue.filter(e=>e!==current);this.shuffle(rest);s.queue=current?[current,...rest]:rest;}
        s.desired_state=s.current_entry_id?(values.play_when_ready===false?'paused':'playing'):'stopped';newTrack=true;
      }else{const index=queue.findIndex(e=>e.id===s.current_entry_id);s.queue=[...queue];s.queue.splice(action==='append'?queue.length:index+1,0,...added);if(!s.current_entry_id)s.current_entry_id=added[0]?.id||null;}
      if(action!=='replace')this.original.push(...added.map(e=>e.id));
    }else if(action==='clear'){s.queue=[];s.current_entry_id=null;s.desired_state='stopped';queueChanged=true;newTrack=true;}
    else if(action==='move'){
      const from=queue.findIndex(e=>e.id===values.entry_id);if(from<0)throw Error('큐 항목을 찾을 수 없습니다.');
      s.queue=queue.filter(e=>e.id!==values.entry_id);const index=values.before_entry_id?s.queue.findIndex(e=>e.id===values.before_entry_id):s.queue.length;
      if(index<0)throw Error('큐 순서가 변경됐습니다.');s.queue.splice(index,0,queue[from]);queueChanged=true;this.original=s.queue.map(e=>e.id);s.shuffled=false;
    }else if(action==='remove'){s.queue=queue.filter(e=>e.id!==values.entry_id);queueChanged=true;if(values.entry_id===s.current_entry_id){s.current_entry_id=s.queue[0]?.id||null;newTrack=true;if(!s.current_entry_id)s.desired_state='stopped';}}
    else if(action==='select'){if(!queue.some(e=>e.id===values.entry_id))throw Error('큐 항목을 찾을 수 없습니다.');s.current_entry_id=values.entry_id!;s.desired_state=values.play_when_ready===false?'paused':'playing';newTrack=true;}
    else if(action==='next'||action==='previous'){
      const i=queue.findIndex(e=>e.id===s.current_entry_id),n=action==='previous'&&s.repeat_mode!=='all'?Math.max(0,i-1):i+(action==='next'?1:-1);
      const selected=queue[n]||(s.repeat_mode==='all'?queue[(n+queue.length)%queue.length]:null);
      if(selected){s.current_entry_id=selected.id;s.desired_state=s.desired_state==='playing'?'playing':'paused';newTrack=true;}else {s.desired_state='stopped';s.position=s.desired_position=0;s.seek_revision++;}
    }else if(action==='repeat')s.repeat_mode=values.repeat_mode!;
    else if(action==='shuffle'){
      s.shuffled=!!values.shuffled;s.queue=[...queue];if(s.shuffled){this.original=queue.map(e=>e.id);const current=queue.find(e=>e.id===s.current_entry_id);const rest=queue.filter(e=>e!==current);this.shuffle(rest);s.queue=current?[current,...rest]:rest;}else{const positions=new Map(this.original.map((id,n)=>[id,n]));s.queue.sort((a,b)=>(positions.get(a.id)||0)-(positions.get(b.id)||0));}queueChanged=true;
    }else if(action==='seek'){s.desired_position=Math.max(0,values.position||0);s.position=s.desired_position;s.seek_revision++;}
    else if(action==='release_output'){s.output={...s.output,connected:false,id:null};s.desired_state='paused';}
    else if(action==='play'){
      if(!s.current_entry_id&&queue.length){s.current_entry_id=queue[0].id;newTrack=true;}
      if(s.observed_state==='error'){
        s.desired_position=s.position;
        s.seek_revision++;
        s.observed_state='pending';
        s.reported_error=null;
      }
      s.desired_state='playing';
    }
    else if(action==='pause')s.desired_state='paused';
    else if(action==='stop'){s.desired_state='stopped';s.desired_position=0;s.position=0;s.seek_revision++;}
    if(newTrack){s.desired_position=0;s.position=0;s.seek_revision++;}
    s.transport_revision++;
    return this.publish(queueChanged,newTrack);
  }
  private shuffle(entries:QueueEntry[]){for(let n=entries.length-1;n>0;n--){const j=Math.floor(crypto.getRandomValues(new Uint32Array(1))[0]/2**32*(n+1));[entries[n],entries[j]]=[entries[j],entries[n]];}}
  report(body:any){
    const old=this.state;if(body.playback_id&&body.playback_id!==old.playback_id||body.entry_id&&body.entry_id!==old.current_entry_id||body.transport_revision&&body.transport_revision!==old.transport_revision)return old;
    const s=this.state={...old,output:{...old.output}};
    s.observed_state=body.state;s.reported_error=body.error??null;s.position=body.position||0;s.desired_position=s.position;s.reported_at=Date.now()/1000;s.reported_sequence=body.sequence||0;
    if(body.state==='ended'){
      if(s.repeat_mode==='one'){s.seek_revision++;s.transport_revision++;s.position=s.desired_position=0;return this.publish(false,true);}
      return this.command('next');
    }
    return this.publish();
  }
}
