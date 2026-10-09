import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const compiled=await build({stdin:{contents:"export {BrowserEndpoint} from './src/playback/BrowserEndpoint'; export {CoreContinuity} from './src/playback/coreContinuity'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {BrowserEndpoint,CoreContinuity}=await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
globalThis.location={hostname:'127.0.0.1'};
const turn=()=>new Promise(r=>setImmediate(r));
class Audio extends EventTarget {
  paused=true;ended=false;readyState=4;currentTime=0;duration=180;src='';error=null;
  pause(){this.paused=true;}
  load(){this.currentTime=0;this.ended=false;this.error=null;}
  removeAttribute(){this.src='';}
  async play(){this.paused=false;this.dispatchEvent(new Event('playing'));}
}
function setup(t,{failure,prepareDelay,wrapApi=a=>a}={}) {
  t.mock.timers.enable({apis:['setTimeout','setInterval']});
  const audio=new Audio(),calls=[];
  let state={id:'session',version:1,queue_version:1,transport_revision:1,seek_revision:1,prepared_transitions:true,
    playback_id:'old',current_entry_id:'a',current:{id:'a',track:{metadata:{duration:180}}},desired_state:'playing',desired_position:150,
    output:{id:'browser',generation:1,connected:true},queue:[{id:'a'},{id:'b'}]};
  const next={token:'prepared',command_id:'command',expected_version:1,transport_revision:1,from_playback_id:'old',
    playback_id:'new',entry_id:'b',expires_in:90,url:'/api/media/song?ticket=prepared',sha256:'a'.repeat(64)};
  const api=async(url,_method,body)=>{
    calls.push({url,body});
    if(url.endsWith('/ticket'))return {url:'/old-audio',entry_id:'a',playback_id:'old'};
    if(url.endsWith('/prepare-next')){await prepareDelay?.();return {next};}
    if(url.includes('/transition')){
      if(failure)await failure(calls.filter(c=>c.url.includes('/transition')).length);
      state={...state,version:2,transport_revision:2,seek_revision:2,playback_id:'new',current_entry_id:'b',
        current:{id:'b',track:{metadata:{duration:180}}},desired_position:0};
    }
    return {session:state,lease_seconds:15};
  };
  const endpoint=new BrowserEndpoint(audio,wrapApi(api),'browser',s=>endpoint.update(s),async()=>{},()=>{},()=>{});
  endpoint.acceptClaim({session:state,lease_token:'lease',lease_seconds:15},performance.now());
  t.after(()=>endpoint.dispose());
  return {audio,endpoint,calls,state};
}
test('prepared browser end reuses the server-selected ticket without another ticket request',async t=>{
  const x=setup(t);await turn();t.mock.timers.tick(1000);await turn();
  assert.equal(x.audio.src,'/old-audio');assert.equal(x.audio.paused,false);
  x.audio.currentTime=180;x.audio.ended=true;x.audio.dispatchEvent(new Event('ended'));await turn();
  assert.equal(x.audio.src,'/api/media/song?ticket=prepared');assert.equal(x.audio.currentTime,0);
  assert.equal(x.calls.filter(c=>c.url.endsWith('/ticket')).length,1);
  assert.equal(x.calls.filter(c=>c.url.includes('/transition')).length,1);
  assert.ok(!x.calls.some(c=>c.body.state==='ended'));
});
test('lost transition response retries the exact receipt instead of advancing again',async t=>{
  let now=0;t.mock.method(performance,'now',()=>now);
  const x=setup(t,{failure:async n=>{if(n===1)throw Error('lost');}});await turn();t.mock.timers.tick(1000);await turn();
  x.audio.currentTime=180;x.audio.ended=true;x.audio.dispatchEvent(new Event('ended'));await turn();
  now=7000;t.mock.timers.tick(7000);await turn();
  const requests=x.calls.filter(c=>c.url.includes('/transition'));
  assert.equal(requests.length,2);assert.deepEqual(requests[0].body,requests[1].body);
  assert.equal(x.audio.src,'/api/media/song?ticket=prepared');
});
test('pause cancels an in-flight next preparation without restarting the current decoder',async t=>{
  let release;const x=setup(t,{prepareDelay:()=>new Promise(r=>{release=r;})});await turn();t.mock.timers.tick(1000);await turn();
  x.endpoint.beginCommand('pause','pause');Object.assign(x.state,{version:2,transport_revision:2,desired_state:'paused'});x.endpoint.update(x.state);
  x.endpoint.finishCommand('pause');release();await turn();
  x.audio.ended=true;x.audio.dispatchEvent(new Event('ended'));await turn();
  assert.equal(x.audio.paused,true);assert.equal(x.calls.filter(c=>c.url.includes('/transition')).length,0);
});
test('queue revision and output takeover invalidate next preparation',async t=>{
  const x=setup(t);await turn();t.mock.timers.tick(1000);await turn();
  x.endpoint.update({...x.state,version:2,queue_version:2});
  x.audio.ended=true;x.audio.dispatchEvent(new Event('ended'));await turn();
  assert.equal(x.calls.filter(c=>c.url.includes('/transition')).length,0);
  x.endpoint.update({...x.state,output:{id:'other',generation:2,connected:true}});
  assert.equal(x.audio.src,'');assert.equal(x.endpoint.owns(),false);
});
test('an ambiguous prepared transition never starts an offline queue from the old occurrence',async t=>{
 let now=0,attempts=0;t.mock.method(performance,'now',()=>now);
 const x=setup(t,{failure:async()=>{throw Error('response lost');},wrapApi:api=>{
   const continuity=new CoreContinuity(api,'fixture','fixture');continuity.detach=async()=>{attempts++;return null;};return continuity.api;
 }});
 await turn();t.mock.timers.tick(1000);await turn();
 x.endpoint.networkLost=true;x.audio.currentTime=180;x.audio.ended=true;x.audio.dispatchEvent(new Event('ended'));await turn();
 now=16000;t.mock.timers.tick(16000);await turn();
 assert.equal(attempts,0);assert.equal(x.endpoint.owns(),false);assert.equal(x.audio.src,'');
});
