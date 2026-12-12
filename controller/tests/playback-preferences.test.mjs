import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/playback/preferences';export * from './src/playback/ScreenAwake';export * from './src/playback/localQueue';export * from './src/playback/previousPresses';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {previousAction,readPlaybackPreferences,validatePlaybackPreferences,playbackDefaults,ScreenAwake,LocalQueue,PreviousPresses}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
const turn=()=>new Promise(resolve=>setImmediate(resolve));
test('previous restarts at three seconds, second press goes back, disabled preference always changes item',()=>{
  assert.equal(previousAction(true,true,3),'seek');assert.equal(previousAction(true,true,0),'previous');assert.equal(previousAction(false,true,90),'previous');assert.equal(previousAction(true,false,90),'previous');
});
test('custom restart thresholds keep the boundary and migrate old preferences without resetting them',()=>{
  assert.equal(previousAction(true,true,4.9,5),'previous');assert.equal(previousAction(true,true,5,5),'seek');
  assert.equal(previousAction(true,true,0,5),'previous');assert.equal(previousAction(false,true,99,5),'previous');
  const legacy={restartPrevious:false,mixCount:200,keepScreenAwake:true};
  assert.deepEqual(validatePlaybackPreferences(legacy),{...legacy,restartPreviousSeconds:3});
  assert.equal(validatePlaybackPreferences({...legacy,restartPreviousSeconds:10}).restartPreviousSeconds,10);
  for(const seconds of [0,31,1.5,'5',null,Infinity])assert.throws(()=>validatePlaybackPreferences({...legacy,restartPreviousSeconds:seconds}));
});
test('invalid or inaccessible preferences safely use defaults',()=>{
  globalThis.localStorage={getItem:()=>'{"mixCount":999999}'};assert.deepEqual(readPlaybackPreferences(),playbackDefaults);
  globalThis.localStorage={getItem:()=>{throw Error('denied');}};assert.deepEqual(readPlaybackPreferences(),playbackDefaults);delete globalThis.localStorage;
});
test('direct skip never starts paused audio; first previous stays on first item; repeat all wraps',()=>{
  const q=new LocalQueue('queue'),tracks=['a','b','c'].map(id=>({id,library_id:'l',metadata:{title:id},available:true}));
  q.command('replace',{},tracks);q.command('pause');q.command('next');assert.equal(q.state.current.asset_id,'b');assert.equal(q.state.desired_state,'paused');
  q.command('previous');q.command('previous');assert.equal(q.state.current.asset_id,'a');assert.equal(q.state.desired_state,'paused');
  q.command('repeat',{repeat_mode:'all'});q.command('previous');assert.equal(q.state.current.asset_id,'c');assert.equal(q.state.desired_state,'paused');
  q.command('play');q.command('next');assert.equal(q.state.current.asset_id,'a');assert.equal(q.state.desired_state,'playing');
  q.command('repeat',{repeat_mode:'off'});q.command('next');q.command('next');q.command('seek',{position:20});q.command('next');assert.equal(q.state.desired_state,'stopped');assert.equal(q.state.position,0);
});
test('wake lease arriving after pause is released, and only active visible sources hold a lease',async()=>{
  let resolve,released=0,calls=0;const acquired=new Promise(r=>resolve=r),key=Symbol(),other=Symbol();
  const manager=new ScreenAwake(()=>{calls++;return acquired;});manager.set(key,true);manager.set(key,false);
  resolve({release:async()=>{released++;}});await turn();assert.equal(manager.status,'off');assert.equal(released,1);
  manager.set(key,true);await turn();manager.set(other,true);manager.remove(key);assert.equal(manager.status,'active');
  manager.visibility(false);await turn();assert.equal(manager.status,'off');assert.equal(released,2);
  manager.visibility(true);await turn();assert.equal(manager.status,'active');manager.remove(other);await turn();assert.equal(released,3);assert.equal(calls,3);
});
test('power-policy rejection does not create a retry loop',async()=>{
  let calls=0;const manager=new ScreenAwake(async()=>{calls++;throw Error('power saving');});manager.set(Symbol(),true);await turn();await turn();assert.equal(calls,1);assert.equal(manager.status,'unavailable');
});

test('three rapid previous presses restart once and then skip two items',async()=>{
  const audio=new LocalQueue('queue');
  audio.command('replace',{start_index:2},['a','b','c'].map(id=>({id,library_id:'l',metadata:{title:id},available:true})));
  const gate=Promise.withResolvers(),presses=new PreviousPresses();
  let operations=0;
  const run=drain=>{operations++;return drain();};
  const actions=[];
  const click=()=>presses.press(run,async first=>{
    const action=first?previousAction(true,true,25):'previous';
    actions.push(action);
    if(first)await gate.promise;
    return audio.command(action,action==='seek'?{position:0}:undefined);
  });
  const first=click(),second=click(),third=click();
  assert.equal(presses.active,true);
  assert.equal(operations,1);
  assert.deepEqual(actions,['seek']);
  gate.resolve();
  const results=await Promise.all([first,second,third]);
  assert.deepEqual(actions,['seek','previous','previous']);
  assert.ok(results.every(s=>s.current.asset_id==='a' && s.desired_state==='playing'));
  assert.equal(presses.active,false);
});
