import test from 'node:test';import assert from 'node:assert/strict';import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/playback/replayGain';export * from './src/playback/replayGainOutput';export * from './src/playback/BrowserPlaybackTools';export * from './src/playback/localQueue';export * from './src/playback/coreResume'",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {replayGainMultiplier:gain,validateReplayGain,BrowserPlaybackTools,LocalQueue,resumeQueue,readResume,replayGainKey,
 replayGainPreferences,replayGainForOutput,subscribeGainOutput}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
test('ReplayGain applies attenuation, album level and safe peak-limited amplification',()=>{
 assert.ok(Math.abs(gain({replaygain_track_gain:'-6 dB'},{mode:'track',preamp:0})-10**(-6/20))<1e-10);
 assert.equal(gain({replaygain_track_gain:'+6 dB'},{mode:'track',preamp:0}),1,'no measured peak: no amplification');
 assert.equal(gain({replaygain_track_gain:'+6 dB',replaygain_track_peak:.8},{mode:'track',preamp:0}),1.25);
 const album={replaygain_track_gain:'-10 dB',replaygain_album_gain:'-3 dB',replaygain_album_peak:1.1};assert.equal(gain(album,{mode:'album',preamp:0}),10**(-3/20));
 assert.equal(gain(album,{mode:'off',preamp:12}),1);assert.equal(gain({},{mode:'track',preamp:-12}),1);
 assert.equal(gain({replaygain_track_gain:'-3 dB'},{mode:'album',preamp:0}),10**(-3/20));
 for(const value of ['NaN','Infinity','6 evil','1e300','999 dB',null])assert.equal(gain({replaygain_track_gain:value},{mode:'track',preamp:0}),1);
 assert.throws(()=>validateReplayGain({mode:'track',preamp:Infinity}));
});
test('Opus R128 gain uses Q7.8 and matches the ReplayGain reference without amplifying unmeasured peaks',()=>{
 const track={mode:'track',preamp:0},album={mode:'album',preamp:0};
 const tags={r128_track_gain:-2816,r128_album_gain:'-2048'};
 assert.equal(gain(tags,track),gain({replaygain_track_gain:'-6 dB'},track));
 assert.equal(gain(tags,album),10**(-3/20));
 assert.equal(gain({r128_track_gain:-2816},album),gain(tags,track));
 assert.equal(gain({...tags,replaygain_track_gain:'-10 dB'},track),10**(-10/20));
 assert.equal(gain({...tags,replaygain_track_gain:'invalid'},track),gain(tags,track));
 assert.equal(gain({r128_track_gain:0,replaygain_track_peak:.5},track),1);
 for(const value of [' -2816','-2816\n','-2816 dB','0000001','-32769',32768,-2816.5,[-2816]]) {
  assert.equal(gain({r128_track_gain:value},track),1);
 }
});
test('device settings preserve old defaults and keep same-name outputs independent',()=>{
 const defaults={mode:'auto',preamp:0},a='a'.repeat(32),b='b'.repeat(32);
 assert.deepEqual(replayGainPreferences(defaults),{...defaults,outputs:{}});
 const saved=replayGainPreferences(JSON.parse(JSON.stringify({...defaults,outputs:{
  [a]:{name:'Synthetic output',mode:'track',preamp:-4},
  [b]:{name:'Synthetic output',mode:'album',preamp:-2},
  ['c'.repeat(32)]:{name:'Invalid',mode:'track',preamp:13},
  invalid:{name:'Invalid',mode:'track',preamp:0},
 }})));
 assert.deepEqual(Object.keys(saved.outputs),[a,b]);
 assert.equal(replayGainForOutput(saved,a).preamp,-4);
 assert.equal(replayGainForOutput(saved,b).mode,'album');
 assert.equal(replayGainForOutput(saved,null).mode,'auto');
 assert.equal(replayGainForOutput(saved,'f'.repeat(32)).preamp,0);
 delete saved.outputs[b];
 assert.equal(replayGainForOutput(saved,b).preamp,0);
});
test('output watchers share a local probe and clear an unverified route',async t=>{
 t.mock.timers.enable({apis:['setTimeout']});
 const original=Object.getOwnPropertyDescriptor(globalThis,'window');
 const output={id:'a'.repeat(32),name:'Synthetic output'};
 let route=output,calls=0;
 const window=new EventTarget();
 window.MusicCoreHost={request:async action=>{assert.equal(action,'gain-output');calls++;return route;}};
 Object.defineProperty(globalThis,'window',{value:window,configurable:true});
 const first=[],second=[];
 const releaseFirst=subscribeGainOutput(value=>first.push(value));
 const releaseSecond=subscribeGainOutput(value=>second.push(value));
 t.after(()=>{
  releaseFirst();releaseSecond();
  if(original)Object.defineProperty(globalThis,'window',original);
  else delete globalThis.window;
 });
 await new Promise(resolve=>setImmediate(resolve));
 assert.equal(calls,1);assert.deepEqual(first,[null,output]);assert.deepEqual(second,first);
 route={id:'unverified',name:'Synthetic output'};
 t.mock.timers.tick(5000);
 await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(first,[null,output,null]);assert.deepEqual(second,first);
 releaseFirst();releaseSecond();
 t.mock.timers.tick(15000);
 assert.equal(calls,2);
});
test('automatic gain follows duplicate queue occurrences, shuffle and saved playback without a second audio graph',async t=>{
 const metadata={title:'Synthetic',duration:90,replaygain_track_gain:'-9 dB',r128_album_gain:-2048};
 const settings=validateReplayGain({mode:'auto',preamp:0});
 const album=10**(-3/20),track=10**(-9/20);
 assert.equal(gain(metadata,settings,true),album);
 assert.equal(gain(metadata,settings,false),track);
 assert.equal(gain({replaygain_track_gain:'-9 dB'},settings,true),track);
 assert.equal(gain({r128_album_gain:-2048},settings,false),1);

 const values=[],audio=new EventTarget();
 let sources=0,disconnects=0;
 const node=()=>({connect(){},disconnect(){disconnects++;}});
 const previousGlobals=new Map();
 let tools;
 t.after(()=>{
  tools?.dispose();
  for(const [name,previous] of previousGlobals){
   if(previous)Object.defineProperty(globalThis,name,previous);
   else delete globalThis[name];
  }
 });
 for(const [name,value] of [
  ['window',new EventTarget()],
  ['localStorage',{getItem:key=>key===replayGainKey?JSON.stringify(settings):null,setItem(){}}],
  ['AudioContext',class {
   destination={};currentTime=0;
   createMediaElementSource(element){assert.equal(element,audio);sources++;return node();}
   createGain(){return {...node(),gain:{setTargetAtTime(value){values.push(value);}}};}
   createBiquadFilter(){return {...node(),frequency:{},Q:{},gain:{setTargetAtTime(){}}};}
   async resume(){}
   async suspend(){}
  }],
 ]){
  previousGlobals.set(name,Object.getOwnPropertyDescriptor(globalThis,name));
  Object.defineProperty(globalThis,name,{value,configurable:true});
 }
 tools=new BrowserPlaybackTools(audio,()=>true,async()=>{},()=>{},assert.fail);
 const apply=state=>tools.track(state.current?.track.metadata??null,state.current?.origin?.kind==='album'&&!state.shuffled);
 const item={id:'same-asset',library_id:'fixture',metadata,available:true};
 const queue=new LocalQueue('fixture');
 queue.command('replace',{source:{catalog:{kind:'album',album_id:'album'}}},[item]);
 queue.command('append',{source:{playlist_id:'list'}},[item]);
 const [fromAlbum,fromPlaylist]=queue.state.queue;
 assert.notEqual(fromAlbum.id,fromPlaylist.id);
 apply(queue.state);
 const initialDisconnects=disconnects;
 queue.command('seek',{position:24});
 queue.command('shuffle',{shuffled:true});apply(queue.state);
 assert.equal(queue.state.position,24);
 queue.command('shuffle',{shuffled:false});apply(queue.state);
 const snapshot=resumeQueue(queue.state,queue.originalOrder,[]);
 const reopened=readResume(JSON.parse(JSON.stringify(snapshot)),{id:queue.state.id,entry_id:fromAlbum.id,playback_id:queue.state.playback_id,position:24});
 assert.equal(reopened.current.origin.kind,'album');assert.equal(reopened.position,24);
 const restored=new LocalQueue('fixture');
 restored.restore({...queue.state,queue:reopened.snapshot.queue,current:reopened.current},reopened.snapshot.original);
 apply(restored.state);
 restored.command('select',{entry_id:fromPlaylist.id});apply(restored.state);
 tools.track({},false);
 assert.deepEqual(values,[album,track,album,track,1]);
 assert.equal(sources,1);
 assert.equal(disconnects,initialDisconnects);
 await tools.set({equalizer:{enabled:true,bands:[2,0,0,0,0]}});
 const withFilters=disconnects;
 assert.ok(withFilters>initialDisconnects);
 await tools.set({equalizer:{enabled:true,bands:[3,0,0,0,0]}});
 assert.equal(disconnects,withFilters);
 await tools.set({equalizer:{enabled:false,bands:[3,0,0,0,0]}});
 assert.ok(disconnects>withFilters);
 assert.equal(values.at(-1),1);
});
