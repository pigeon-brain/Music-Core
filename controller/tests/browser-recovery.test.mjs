import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';

const compiled=await build({stdin:{contents:"export {BrowserEndpoint} from './src/playback/BrowserEndpoint'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {BrowserEndpoint}=await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
globalThis.location={hostname:'127.0.0.1'};
const turn=()=>new Promise(resolve=>setImmediate(resolve));
class Audio extends EventTarget {
  paused=true;ended=false;readyState=4;currentTime=0;duration=180;src='';error=null;denied=false;
  pause(){this.paused=true;}
  load(){this.error=null;this.ended=false;this.currentTime=0;}
  removeAttribute(name){if(name==='src')this.src='';}
  async play(){if(this.denied)throw new DOMException('gesture','NotAllowedError');this.paused=false;this.dispatchEvent(new Event('playing'));}
}
function snapshot(){return {id:'session',version:1,transport_revision:1,seek_revision:1,playback_id:'play-1',current_entry_id:'entry',current:{id:'entry',track:{metadata:{duration:180}}},desired_state:'playing',desired_position:5,position:5,queue:[{id:'entry'}],output:{id:'browser',generation:1,connected:true}};}
function setup(t,{ticketFailure,converted=false,denied=false,awaitingPlay=false}={}){
  t.mock.timers.enable({apis:['setTimeout','setInterval']});
  const audio=new Audio();audio.denied=denied;const state=snapshot(),tickets=[],reports=[];
  if(awaitingPlay)state.desired_state='paused';
  const api=async(url,method,body)=>{
    if(url.endsWith('/ticket')){
      tickets.push(body);
      if(ticketFailure)await ticketFailure(tickets.length);
      return {url:'/audio-'+tickets.length,entry_id:state.current_entry_id,playback_id:state.playback_id,
        ...(converted?{stream:{profile:'mp3',start:body.start}}:{})};
    }
    reports.push(body);return {session:state,lease_seconds:15};
  };
  const endpoint=new BrowserEndpoint(audio,api,'browser',s=>endpoint.update(s),async()=>{},()=>{},()=>{});
  t.after(()=>endpoint.dispose());
  endpoint.acceptClaim({session:state,lease_token:'lease',lease_seconds:15},performance.now(),undefined,awaitingPlay);
  return {audio,state,tickets,reports,endpoint};
}

test('a parked output reports the existing paused position without requesting audio until play',async t=>{
  const x=setup(t,{awaitingPlay:true});
  await turn();
  assert.equal(x.endpoint.owns(),true);
  assert.equal(x.audio.paused,true);
  assert.equal(x.tickets.length,0);
  assert.equal(x.reports.at(-1).state,'paused');
  assert.equal(x.reports.at(-1).position,5);
  Object.assign(x.state,{transport_revision:2,seek_revision:2,desired_position:31});
  x.endpoint.update(x.state);await turn();
  assert.equal(x.tickets.length,0);
  assert.equal(x.reports.at(-1).position,31);
  Object.assign(x.state,{transport_revision:3,desired_state:'playing'});
  x.endpoint.update(x.state);await turn();
  assert.equal(x.tickets.length,1);
  assert.equal(x.tickets[0].start,31);
  assert.equal(x.audio.currentTime,31);
  assert.equal(x.audio.paused,false);
});

test('a transient ticket failure recovers the same track without another play command',async t=>{
  const x=setup(t,{ticketFailure:async n=>{if(n===1)throw Object.assign(new Error('temporary'),{status:503});}});
  await turn();assert.equal(x.audio.paused,true);assert.equal(x.reports.at(-1).state,'loading');
  x.endpoint.update({...x.state,server_time:2});await turn();assert.equal(x.tickets.length,1);
  t.mock.timers.tick(1000);await turn();
  assert.equal(x.tickets.length,2);assert.equal(x.audio.paused,false);assert.equal(x.audio.currentTime,5);
  assert.equal(x.reports.at(-1).state,'playing');assert.equal(x.state.queue.length,1);
});

for(const converted of [false,true])test(`network recovery keeps the ${converted?'converted':'original'} stream position`,async t=>{
  const x=setup(t,{converted});await turn();
  x.audio.currentTime=converted?32:37;x.audio.paused=true;x.audio.error={code:2};x.audio.dispatchEvent(new Event('error'));await turn();
  t.mock.timers.tick(1000);await turn();
  assert.equal(x.tickets.length,2);assert.equal(x.tickets[1].start,37);assert.equal(x.audio.paused,false);
  assert.equal(x.endpoint.position(),37);
});

for(const status of [401,403,404,409,422])test(`HTTP ${status} is not silently retried`,async t=>{
  const x=setup(t,{ticketFailure:async()=>{throw Object.assign(new Error('permanent'),{status});}});
  await turn();t.mock.timers.tick(7000);await turn();assert.equal(x.tickets.length,1);assert.equal(x.audio.paused,true);
});

test('autoplay permission denial requires a user gesture, not a recovery loop',async t=>{
  const x=setup(t,{denied:true});await turn();t.mock.timers.tick(7000);await turn();
  assert.equal(x.tickets.length,1);assert.equal(x.reports.at(-1).error,'autoplay');
  x.audio.denied=false;await x.endpoint.allowAudio();assert.equal(x.audio.paused,false);
});

test('pause and output takeover cancel a queued network retry',async t=>{
  const x=setup(t);await turn();
  x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
  x.endpoint.beginCommand('pause','pause');
  Object.assign(x.state,{version:2,transport_revision:2,desired_state:'paused'});
  x.endpoint.update(x.state);x.endpoint.finishCommand('pause');await turn();
  const count=x.tickets.length;t.mock.timers.tick(1000);await turn();assert.equal(x.tickets.length,count);assert.equal(x.audio.paused,true);
  x.endpoint.update({...x.state,output:{id:'other',generation:2,connected:true}});
  t.mock.timers.tick(7000);await turn();assert.equal(x.endpoint.owns(),false);assert.equal(x.audio.src,'');
});

test('persistent failures stop after three additional attempts',async t=>{
  const x=setup(t,{ticketFailure:async()=>{throw Object.assign(new Error('temporary'),{status:503});}});await turn();
  for(const delay of [1000,2000,4000]){t.mock.timers.tick(delay);await turn();}
  assert.equal(x.tickets.length,4);
  t.mock.timers.tick(30000);await turn();assert.equal(x.tickets.length,4);assert.equal(x.audio.paused,true);assert.equal(x.reports.at(-1).state,'error');
});

test('disposed player does not retry or resume an earlier track',async t=>{
  const x=setup(t,{ticketFailure:async()=>{throw Object.assign(new Error('temporary'),{status:503});}});await turn();
  x.endpoint.dispose();t.mock.timers.tick(7000);await turn();assert.equal(x.tickets.length,1);assert.equal(x.audio.src,'');
});

test('a failed metadata reload retains the interrupted position for the next attempt',async t=>{
  const x=setup(t);await turn();
  x.audio.currentTime=37;x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
  const load=x.audio.load.bind(x.audio);let loads=0;
  x.audio.load=()=>{load();if(++loads===1){x.audio.readyState=0;queueMicrotask(()=>{x.audio.error={code:2};x.audio.dispatchEvent(new Event('error'));});}else x.audio.readyState=4;};
  t.mock.timers.tick(1000);await turn();t.mock.timers.tick(2000);await turn();
  assert.equal(x.tickets.length,3);assert.equal(x.tickets[1].start,37);assert.equal(x.tickets[2].start,37);assert.equal(x.audio.currentTime,37);assert.equal(x.audio.paused,false);
});

test('brief playing events do not reset the retry budget',async t=>{
  const x=setup(t);await turn();
  for(const delay of [1000,2000,4000]){
    x.audio.currentTime=20;x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
    t.mock.timers.tick(delay);await turn();assert.equal(x.audio.paused,false);
  }
  x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();t.mock.timers.tick(30000);await turn();
  assert.equal(x.tickets.length,4);assert.equal(x.audio.paused,true);
});

test('a response from an in-flight retry cannot resume after pause',async t=>{
  let release;const pending=new Promise(resolve=>{release=resolve;});
  const x=setup(t,{ticketFailure:async n=>{if(n===2)await pending;}});await turn();
  x.audio.currentTime=37;x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
  t.mock.timers.tick(1000);await turn();assert.equal(x.tickets.length,2);
  x.endpoint.beginCommand('pause','pause');Object.assign(x.state,{version:2,transport_revision:2,desired_state:'paused'});x.endpoint.update(x.state);x.endpoint.finishCommand('pause');await turn();
  release();await turn();assert.equal(x.audio.paused,true);
});

test('thirty seconds of sustained playback restores the recovery budget',async t=>{
  let now=0;t.mock.method(performance,'now',()=>now);
  const x=setup(t);await turn();
  for(const delay of [1000,2000,4000]){
    x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
    now+=delay;t.mock.timers.tick(delay);await turn();
  }
  for(let n=0;n<31;n++){now+=1000;t.mock.timers.tick(1000);await turn();}
  x.audio.currentTime=40;x.audio.error={code:2};x.audio.paused=true;x.audio.dispatchEvent(new Event('error'));await turn();
  now+=1000;t.mock.timers.tick(1000);await turn();
  assert.equal(x.tickets.length,5);assert.equal(x.tickets.at(-1).start,40);assert.equal(x.audio.paused,false);
});

test('slow metadata loading renews the lease without reporting playback or losing the requested position',async t=>{
  let now=0;t.mock.method(performance,'now',()=>now);
  const x=setup(t);x.audio.readyState=0;await turn();
  for(let n=0;n<16;n++){now+=1000;t.mock.timers.tick(1000);await turn();}
  assert.equal(x.endpoint.owns(),true);assert.equal(x.audio.paused,true);
  assert.ok(x.reports.some(r=>r.state==='loading'&&r.position===5));
  x.audio.readyState=4;x.audio.dispatchEvent(new Event('loadedmetadata'));await turn();
  assert.equal(x.audio.paused,false);assert.equal(x.audio.currentTime,5);
});

test('a slow ticket response keeps the output lease while Core reports still succeed',async t=>{
  let now=0;t.mock.method(performance,'now',()=>now);
  let release;const pending=new Promise(resolve=>{release=resolve;});
  const x=setup(t,{ticketFailure:async n=>{if(n===1)await pending;}});await turn();
  for(let n=0;n<20;n++){now+=1000;t.mock.timers.tick(1000);await turn();}
  assert.equal(x.endpoint.owns(),true);assert.equal(x.audio.paused,true);
  assert.ok(x.reports.length>=3&&x.reports.every(r=>r.state==='loading'&&r.position===5));
  release();await turn();assert.equal(x.audio.paused,false);assert.equal(x.audio.currentTime,5);
});

test('manual retry opens a fresh ticket and preserves position after a decoder error', async t=>{
  const x=setup(t);await turn();
  x.audio.currentTime=37;
  x.audio.paused=true;
  x.audio.error={code:3};
  x.audio.dispatchEvent(new Event('error'));
  await turn();
  assert.equal(x.reports.at(-1).error,'decode');
  assert.equal(x.reports.at(-1).position,37);
  t.mock.timers.tick(7000);await turn();
  assert.equal(x.tickets.length,1);
  Object.assign(x.state,{version:2,transport_revision:2,seek_revision:2,desired_position:37});
  x.endpoint.update(x.state);await turn();
  assert.equal(x.tickets.length,2);
  assert.equal(x.tickets[1].start,37);
  assert.equal(x.audio.currentTime,37);
  assert.equal(x.reports.at(-1).state,'playing');
  assert.equal(x.reports.at(-1).entry_id,'entry');
});

test('an expired paused output reconnects to its own queue at the local cursor',async t=>{
  t.mock.timers.enable({apis:['setTimeout','setInterval']});
  let now=10000;
  t.mock.method(performance,'now',()=>now);
  const state={...snapshot(),output_reconnect:true,desired_state:'paused'};
  const audio=new Audio();
  let lost=false;
  const claims=[];
  const api=async (url,_method,body)=>{
    if(url.endsWith('/output/ticket'))return {url:'/audio',entry_id:'entry',playback_id:'play-1'};
    if(url.includes('/output/report')){
      if(lost)throw new TypeError('offline');
      return {session:state,lease_seconds:15};
    }
    if(url.endsWith('/output/claim')){
      claims.push(body);
      return {lease_token:'renewed',lease_seconds:15,session:{
        ...state,version:2,transport_revision:2,seek_revision:2,desired_position:body.reconnect.position,
        output:{...state.output,generation:2}
      }};
    }
    return {...state,observed_state:'offline',output:{...state.output,connected:false}};
  };
  const player=new BrowserEndpoint(audio,api,'browser',()=>{},async()=>{},()=>{},()=>{});
  t.after(()=>player.dispose());
  player.acceptClaim({lease_token:'old',lease_seconds:15,session:state},now);
  await turn();
  audio.currentTime=42;lost=true;
  now=18000;t.mock.timers.tick(1000);await turn();
  now=26000;t.mock.timers.tick(1000);await turn();
  assert.equal(player.owns(),false);
  lost=false;
  await player.reconnectOutput();
  await turn();
  assert.equal(claims.length,1);
  assert.deepEqual(claims[0].reconnect,{position:42,paused:true});
  assert.equal(player.owns(),true);
  assert.equal(audio.currentTime,42);
  assert.equal(audio.paused,true);
});
