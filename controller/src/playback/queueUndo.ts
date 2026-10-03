import type {Action,ActionValues,PlaybackState} from './types';
type Item={id:string;asset:string};
type Edit={session:string;before:Item[];after:string[];version?:number;transport:number;action:Action;entry?:string;current:string|null;afterCurrent:string|null;position:number;playing:boolean};
const editable=new Set<Action>(['clear','remove','move','append','insert_next','replace']);
const ids=(s:PlaybackState)=>s.queue?.map(e=>e.id)||[];
const same=(a:string[],b:string[])=>a.length===b.length&&a.every((id,i)=>id===b[i]);
/** One compact, session-only edit. No covers, metadata, persisted history or redo stack. */
export class QueueUndo {
 private edit:Edit|null=null;
 clear(){this.edit=null;}
 canUndo(s:PlaybackState|null){return !!s&&!!this.edit&&s.id===this.edit.session&&s.queue!==null&&(this.edit.version!==undefined?s.queue_version===this.edit.version:s.queue.length===this.edit.after.length&&s.queue.every((t,i)=>t.id===this.edit!.after[i]));}
 remember(before:PlaybackState,after:PlaybackState,action:Action,values:ActionValues,position=before.position){
  if(!editable.has(action))return;
  if(before.id!==after.id||before.queue===null||after.queue===null){this.clear();return;}
  if(same(ids(before),ids(after)))return;
  this.edit={session:before.id,before:before.queue.map(e=>({id:e.id,asset:e.asset_id})),after:ids(after),version:after.queue_version,transport:after.transport_revision,action,entry:values.entry_id,
   current:before.current_entry_id,afterCurrent:after.current_entry_id,position,playing:before.desired_state==='playing'};
 }
 async undo(read:()=>PlaybackState|null,send:(action:Action,values?:ActionValues)=>Promise<PlaybackState>){
  const e=this.edit;if(!e||!this.canUndo(read())){this.clear();throw Error('다른 곳에서 재생목록이 변경됐습니다.');}
  let expected=e.after,version=e.version;
  const command=async(action:Action,values:ActionValues={})=>{
   const s=read();if(!s||s.id!==e.session||s.queue===null||version!==undefined&&s.queue_version!==version||!same(ids(s),expected))throw Error('되돌리는 중 재생목록이 변경됐습니다.');
   const result=await send(action,values);const next=read();expected=result.queue===null?expected:ids(result);version=result.queue_version;
   if(!next||next.id!==e.session||next.queue===null||version!==undefined&&next.queue_version!==version||!same(ids(next),expected))throw Error('되돌리는 중 재생목록이 변경됐습니다.');
  };
  const unchangedTransport=read()?.transport_revision===e.transport;
  const restoreCurrent=read()?.current_entry_id===e.afterCurrent;
  if(!e.before.length){await command('clear');this.clear();return;}
  // Reordering never reloads audio. An added/removed occurrence is addressed by queue ID, not song ID.
  if(e.action==='move'){
   const i=e.before.findIndex(t=>t.id===e.entry);await command('move',{entry_id:e.entry,before_entry_id:e.before[i+1]?.id||null});
  }else if(e.action==='remove'){
   const i=e.before.findIndex(t=>!expected.includes(t.id)),item=e.before[i];
   await command('append',{source:{asset_ids:[item.asset]}});
   const added=read()!.queue!.find(t=>!e.after.includes(t.id))!;
   await command('move',{entry_id:added.id,before_entry_id:e.before[i+1]?.id||null});
   if(restoreCurrent&&e.current===item.id){await command('select',{entry_id:added.id,play_when_ready:false});await command('seek',{position:e.position});if(e.playing&&unchangedTransport)await command('play');}
  }else if((e.action==='append'||e.action==='insert_next')&&e.after.length-e.before.length<=20){
   const previous=new Set(e.before.map(t=>t.id));for(const id of e.after)if(!previous.has(id))await command('remove',{entry_id:id});
  }else{
   const live=read()!,added=e.action==='append'||e.action==='insert_next';
   const selected=added?live.current_entry_id:restoreCurrent?e.current:live.current_entry_id,index=e.before.findIndex(t=>t.id===selected);
   const position=added&&index>=0?live.position:restoreCurrent?e.position:live.position,playing=added?live.desired_state==='playing':restoreCurrent?e.playing&&unchangedTransport:live.desired_state==='playing';
   if(read()!.shuffled)await command('shuffle',{shuffled:false});
   await command('replace',{source:{asset_ids:e.before.map(t=>t.asset)},start_index:Math.max(0,index),play_when_ready:false});
   if(index>=0){await command('seek',{position});if(playing)await command('play');}
  }
  this.clear();
 }
}
