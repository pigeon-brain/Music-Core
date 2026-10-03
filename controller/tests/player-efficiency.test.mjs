import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const compiled=await build({stdin:{contents:"export * from './src/playback/presentation';export * from './src/playback/localQueue';export * from './src/playback/NativeEndpoint';export * from './src/connectionBridge'",resolveDir:process.cwd()},bundle:true,write:false,platform:'node',format:'esm'});
const {presentationChanged,LocalQueue,NativeEndpoint,restoreConnectionToken}=await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
test('progress reports do not invalidate catalog; seek, stop, queue and metadata changes do',()=>{
 const queue=new LocalQueue('test');queue.command('replace',{},[{id:'a',metadata:{title:'A'},available:true,library_id:'a'}]);
 const before=queue.state;
 const playing=queue.report({state:'playing',position:1});assert.equal(presentationChanged(before,playing),true);
 for(let i=2;i<=100;i++){const previous=queue.state,next=queue.report({state:'playing',position:i});assert.equal(presentationChanged(previous,next),false);assert.equal(next.queue,previous.queue);}
 const current=queue.state;assert.equal(presentationChanged(current,queue.command('seek',{position:5})),true);
 queue.command('pause');const paused=queue.report({state:'paused',position:5});assert.equal(presentationChanged(paused,{...paused,position:6}),true);
 assert.equal(presentationChanged(current,{...current,current:{...current.current,track:{...current.current.track,metadata:{title:'changed'}}}}),true);
 assert.equal(presentationChanged(current,queue.command('clear')),true);
});
test('native commands reuse only applied queues, serialize updates, and resend after errors',async t=>{
 globalThis.window=new EventTarget();globalThis.sessionStorage={removeItem(){},setItem(){}};
 const requests=[],waiting=[];let outstanding=0,peak=0;
 window.MusicCoreHost={request:async action=>action==='context'?{id:'native',kind:'subsonic'}:{token:''}};
 const bridge=window.MusicCoreNativeBridge={postMessage(text){const call=JSON.parse(text);
  const answer=(result,error)=>bridge.onmessage({data:JSON.stringify({id:call.id,result,error})});
  if(call.action==='hello')return queueMicrotask(()=>answer({clientId:'device',sessionId:'native'}));
  requests.push(call.body);outstanding++;peak=Math.max(peak,outstanding);waiting.push((result,error)=>{outstanding--;answer(result,error);});
 }};
 await restoreConnectionToken();const adapter=await NativeEndpoint.connect('');
 const queue=new LocalQueue('native');queue.command('replace',{},Array.from({length:5000},(_,i)=>({id:'song-'+i,metadata:{title:'Song '+i,artist:['Artist'],duration:180},available:true,library_id:'remote'})));
 queue.state.output={id:'device',connected:true,generation:1};
 const turn=()=>new Promise(resolve=>setImmediate(resolve));
 adapter.update(queue.state);await turn();assert.ok(requests[0].queue);
 adapter.update(queue.command('pause'));adapter.update(queue.command('play'));
 waiting.shift()({applied:true});await turn();assert.equal(requests.length,2);assert.equal(requests[1].queue,null);assert.equal(requests[1].desired_state,'playing');
 const full=Buffer.byteLength(JSON.stringify(requests[0])),compact=Buffer.byteLength(JSON.stringify(requests[1]));assert.ok(compact<2000);t.diagnostic(`5000-track bridge: full ${full} bytes; transport ${compact} bytes`);
 waiting.shift()(null,'service restarted');await turn();adapter.update(queue.state);await turn();assert.ok(requests[2].queue);waiting.shift()({applied:true});await turn();
 adapter.update(queue.command('clear'));await turn();assert.deepEqual(requests[3].queue,[]);waiting.shift()({applied:true});await turn();assert.equal(peak,1);
 delete window.MusicCoreNativeBridge;delete window.MusicCoreHost;
});
