import test from 'node:test';import assert from 'node:assert/strict';import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/playback/queueUndo';export * from './src/playback/localQueue';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {QueueUndo,LocalQueue}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
const track=id=>({id,library_id:'lib',metadata:{title:id},available:true});
function fixture(){const queue=new LocalQueue('one');queue.command('replace',{},['a','b','a','c'].map(track));queue.command('seek',{position:42});const undo=new QueueUndo();const sent=[];
 const send=async(action,values={})=>{sent.push(action);return queue.command(action,values,(values.source?.asset_ids||[]).map(track));};
 const edit=async(action,values={},tracks=[])=>{const before=queue.state;const after=queue.command(action,values,tracks);undo.remember(before,after,action,values);};
 return {queue,undo,sent,send,edit,restore:()=>undo.undo(()=>queue.state,send)};}
const order=q=>q.state.queue.map(t=>t.asset_id);
test('clear restores duplicate occurrences, selected index, position and paused or playing state, once',async()=>{
 for(const playing of [true,false]){const f=fixture();if(!playing)f.queue.command('pause');await f.edit('clear');assert.equal(f.undo.canUndo(f.queue.state),true);await f.restore();assert.deepEqual(order(f.queue),['a','b','a','c']);assert.equal(f.queue.state.position,42);assert.equal(f.queue.state.desired_state,playing?'playing':'paused');assert.equal(f.undo.canUndo(f.queue.state),false);}
});
test('drag undo keeps current playback identity and position',async()=>{const f=fixture(),id=f.queue.state.playback_id,current=f.queue.state.current_entry_id;await f.edit('move',{entry_id:f.queue.state.queue[2].id,before_entry_id:f.queue.state.queue[0].id});await f.restore();assert.deepEqual(order(f.queue),['a','b','a','c']);assert.equal(f.queue.state.playback_id,id);assert.equal(f.queue.state.current_entry_id,current);assert.equal(f.queue.state.position,42);assert.deepEqual(f.sent,['move']);});
test('remove restores exactly one occurrence at its original position',async()=>{const f=fixture(),id=f.queue.state.playback_id;await f.edit('remove',{entry_id:f.queue.state.queue[2].id});await f.restore();assert.deepEqual(order(f.queue),['a','b','a','c']);assert.equal(f.queue.state.playback_id,id);});
test('removing current restores its position; append and insert-next undo retain existing audio',async()=>{const f=fixture();await f.edit('remove',{entry_id:f.queue.state.current_entry_id});await f.restore();assert.equal(f.queue.state.current.asset_id,'a');assert.equal(f.queue.state.position,42);
 for(const action of ['append','insert_next']){const x=fixture(),id=x.queue.state.playback_id;await x.edit(action,{},[track('a'),track('extra')]);await x.restore();assert.deepEqual(order(x.queue),['a','b','a','c']);assert.equal(x.queue.state.playback_id,id);}
});
test('only last edit remains; queue changes/session change invalidate undo but position reports do not',async()=>{const f=fixture();await f.edit('append',{},[track('last')]);await f.edit('remove',{entry_id:f.queue.state.queue[1].id});f.queue.report({state:'playing',position:51});assert.equal(f.undo.canUndo(f.queue.state),true);await f.restore();assert.deepEqual(order(f.queue),['a','b','a','c','last']);
 await f.edit('clear');f.queue.command('append',{},[track('other')]);assert.equal(f.undo.canUndo(f.queue.state),false);await assert.rejects(f.restore(),/변경/);assert.equal(f.undo.canUndo({...f.queue.state,id:'two'}),false);
});
test('concurrent change between undo commands aborts subsequent commands',async()=>{const f=fixture();await f.edit('remove',{entry_id:f.queue.state.queue[2].id});let calls=0;await assert.rejects(f.undo.undo(()=>f.queue.state,async(a,v)=>{calls++;const result=await f.send(a,v);f.queue.command('append',{},[track('remote')]);return result;}),/변경/);assert.equal(calls,1);assert.ok(order(f.queue).includes('remote'));});
test('transport pause after edit is not undone into autoplay',async()=>{const f=fixture();await f.edit('clear');f.queue.command('pause');await f.restore();assert.equal(f.queue.state.desired_state,'paused');});

test('large additions restore live position with bounded command count instead of one request per song',async()=>{const f=fixture();await f.edit('append',{},Array.from({length:100},(_,i)=>track(`added-${i}`)));f.queue.report({state:'playing',position:75});await f.restore();assert.deepEqual(order(f.queue),['a','b','a','c']);assert.equal(f.queue.state.position,75);assert.equal(f.queue.state.desired_state,'playing');assert.ok(f.sent.length<=4);});

test('undo from an originally empty queue uses clear, never an invalid empty asset source',async()=>{const f=fixture();f.queue.command('clear');await f.edit('replace',{},[track('new')]);await f.restore();assert.equal(f.queue.state.queue.length,0);assert.deepEqual(f.sent,['clear']);});
