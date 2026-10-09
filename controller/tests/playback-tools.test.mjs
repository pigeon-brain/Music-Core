import test from 'node:test';import assert from 'node:assert/strict';import {build} from 'esbuild';
const bundle=await build({entryPoints:['src/playback/BrowserPlaybackTools.ts'],bundle:true,platform:'node',format:'esm',write:false});
const {BrowserPlaybackTools}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
globalThis.localStorage={getItem:()=>null,setItem:()=>{}};
globalThis.window=new EventTarget();
class Audio extends EventTarget{paused=false;ended=false;playbackRate=1;defaultPlaybackRate=1;preservesPitch=false;pause(){this.paused=true;}load(){this.playbackRate=this.defaultPlaybackRate;}}
const wait=ms=>new Promise(r=>setTimeout(r,ms));
test('speed affects the audio engine; invalid combined patch is atomic',async()=>{
 const a=new Audio(),t=new BrowserPlaybackTools(a,()=>true,async()=>{},()=>{},()=>{});
 await t.set({speed:1.5});assert.equal(a.playbackRate,1.5);assert.equal(a.preservesPitch,true);
 a.load();assert.equal(a.playbackRate,1.5,'speed survives loading the next track');
 await assert.rejects(t.set({speed:.75,minutes:181}));assert.equal(a.playbackRate,1.5);
 t.dispose();
});
test('timer waits for current song then blocks ordinary ended advancement exactly once',async()=>{
 const a=new Audio();let pauses=0,advances=0;
 const t=new BrowserPlaybackTools(a,()=>true,async()=>{pauses++;a.pause();},()=>{},()=>{});
 a.addEventListener('ended',()=>advances++);
 t.set({minutes:.0002,finishTrack:true});await wait(40);assert.equal(t.state.waiting,true);assert.equal(pauses,0);
 a.ended=true;a.dispatchEvent(new Event('ended'));await wait(0);
 assert.equal(pauses,1);assert.equal(advances,0);assert.equal(t.blocked(),true);assert.equal(t.state.deadline,null);t.dispose();
});
test('immediate timer, replacement, cancellation and output loss do not pause another session',async()=>{
 const a=new Audio();let pauses=0,owns=true;const t=new BrowserPlaybackTools(a,()=>owns,async()=>{pauses++;a.pause();},()=>{},()=>{});
 t.set({minutes:.0002});t.set({minutes:0});await wait(40);assert.equal(pauses,0);
 t.set({minutes:.0002});owns=false;await wait(40);assert.equal(pauses,0);assert.equal(t.state.deadline,null);
 owns=true;t.set({minutes:.0002});await wait(40);assert.equal(pauses,1);assert.equal(t.blocked(),true);t.resume();assert.equal(t.blocked(),false);t.dispose();
});
