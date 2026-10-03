import test,{after} from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import ts from 'typescript';
const compile=source=>ts.transpileModule(source,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
const url=source=>`data:text/javascript;base64,${Buffer.from(compile(source)).toString('base64')}`;
const quality=url(await readFile(new URL('../src/playback/streamQuality.ts',import.meta.url),'utf8'));
const types=url(await readFile(new URL('../src/playback/types.ts',import.meta.url),'utf8'));
const endpointSource=(await readFile(new URL('../src/playback/BrowserEndpoint.ts',import.meta.url),'utf8')).replace("from './streamQuality'",`from '${quality}'`).replace("from './types'",`from '${types}'`);
const {BrowserEndpoint}=await import(url(endpointSource));
const {browserContext,browserProfileId,refreshDesktopContext,qualityContextKey}=await import(quality);
globalThis.location={hostname:'music.example.invalid'};
const realNow=Date.now;let clock=realNow();Date.now=()=>clock;after(()=>{Date.now=realNow;});
const probe=()=>{clock+=15001;return refreshDesktopContext();};

class Audio extends EventTarget {
  loads=0;pauses=0;
  paused=true;currentTime=0;duration=120;readyState=4;error=null;ended=false;src='';
  pause(){this.pauses++;this.paused=true;}
  play(){this.paused=false;return Promise.resolve();}
  load(){this.loads++;this.currentTime=0;}
  removeAttribute(){this.src='';}
}
const settle=async()=>{for(let i=0;i<5;i++)await new Promise(resolve=>setImmediate(resolve));};
function globals(connection={}) {
  Object.defineProperty(globalThis,'navigator',{configurable:true,value:{connection}});
  const map=new Map();globalThis.localStorage={getItem:k=>map.get(k),setItem:(k,v)=>map.set(k,v)};
}

test('browser keeps a settings identity and does not treat effective 4g as cellular',()=>{
  globals({effectiveType:'4g'});
  assert.equal(browserProfileId(),browserProfileId());assert.equal(browserContext().network,'unknown');
  navigator.connection.type='wifi';assert.equal(browserContext().network,'unmetered');
  navigator.connection.saveData=true;assert.equal(browserContext().network,'metered');
});

test('converted seek and quality changes retain absolute position without double seek',async()=>{
  globals({type:'wifi'});
  const audio=new Audio(),calls=[];
  let prefsVersion=0,original=false;
  let state={id:'session',version:1,transport_revision:1,seek_revision:1,playback_id:'play',current_entry_id:'entry',
    current:{track:{metadata:{duration:120}}},output:{id:'client',connected:true,generation:1,quality:{version:0}},desired_state:'playing',desired_position:20};
  const api=async(path,method,body)=>{
    calls.push({path,body});
    if(path.endsWith('/quality'))return {playback_id:'play',quality_version:prefsVersion,stream:{profile:original?null:{codec:'mp3'}}};
    if(path.endsWith('/ticket'))return {url:'/test-media',entry_id:'entry',playback_id:'play',stream:{profile:original?null:{codec:'mp3'},start:original?0:body.start}};
    return {session:state,lease_seconds:15};
  };
  const endpoint=new BrowserEndpoint(audio,api,'client',()=>{},async()=>{},()=>{},()=>{});
  try {
    endpoint.acceptClaim({lease_token:'lease',lease_seconds:15,session:state},performance.now());await settle();
    assert.equal(calls.find(c=>c.path.endsWith('/ticket')).body.start,20);
    assert.equal(audio.currentTime,0);
    audio.currentTime=7;audio.dispatchEvent(new Event('playing'));await settle();
    assert.equal(calls.filter(c=>c.path.includes('/report')).at(-1).body.position,27);
    state={...state,version:2,transport_revision:2,seek_revision:2,desired_position:90};endpoint.update(state);await settle();
    assert.equal(calls.filter(c=>c.path.endsWith('/ticket')).at(-1).body.start,90);
    assert.equal(audio.currentTime,0);
    audio.currentTime=5;original=true;prefsVersion++;
    state={...state,output:{...state.output,quality:{version:prefsVersion}}};endpoint.update(state);await settle();
    assert.equal(calls.filter(c=>c.path.endsWith('/ticket')).at(-1).body.start,95);
    assert.equal(audio.currentTime,95);
  } finally {endpoint.dispose();}
});

test('startup route discovery and temporary lost probes keep one decoder and one stream',async()=>{
  globals({type:'wifi'});
  let snapshot={route:'unknown',route_verified:false};
  globalThis.window={MusicCoreDesktop:{platform:'win32',snapshot:async()=>snapshot}};
  await probe();
  const audio=new Audio(),calls=[];
  const state={id:'session',version:1,transport_revision:1,seek_revision:1,playback_id:'play',current_entry_id:'entry',
    current:{track:{metadata:{duration:120}}},output:{id:'client',connected:true,generation:1,quality:{version:0}},desired_state:'playing',desired_position:0};
  const api=async(path,method,body)=>{
    calls.push(path);
    if(path.endsWith('/quality'))return {playback_id:'play',quality_version:0,stream:{profile:null}};
    if(path.endsWith('/ticket'))return {url:'/original',entry_id:'entry',playback_id:'play',quality_version:0,stream:{profile:null}};
    return {session:state,lease_seconds:15};
  };
  const endpoint=new BrowserEndpoint(audio,api,'client',()=>{},async()=>{},()=>{},()=>{});
  try {
    endpoint.acceptClaim({lease_token:'lease',lease_seconds:15,session:state},performance.now());await settle();
    const loads=audio.loads,pauses=audio.pauses;
    for(let poll=0;poll<30;poll++) {
      snapshot=poll%2 ? {route:'unknown',route_verified:false} :
        {route:'bluetooth',route_verified:true,device_name:`Headset ${poll}`,max_sample_rate:48000};
      audio.currentTime=poll+1;
      await probe();endpoint.update(state);await settle();
      assert.equal(audio.currentTime,poll+1);assert.equal(audio.paused,false);
    }
    assert.equal(calls.filter(p=>p.endsWith('/ticket')).length,1);
    assert.equal(calls.filter(p=>p.endsWith('/quality')).length,1);
    assert.equal(audio.loads,loads);assert.equal(audio.pauses,pauses);
  } finally {endpoint.dispose();delete globalThis.window;}
});

test('desktop device setting changes affect policy while mixer telemetry alone does not',async()=>{
  globals({type:'wifi'});
  let snapshot={platform:'windows',route:'unknown',route_verified:true,device_name:'Test DAC',os_sample_rate:48000,mix_sample_rate:48000};
  globalThis.window={MusicCoreDesktop:{platform:'win32',snapshot:async()=>snapshot}};
  await probe();const first=qualityContextKey();
  assert.equal(browserContext().os_sample_rate,48000);assert.equal(browserContext().profile_id,browserProfileId());
  snapshot={...snapshot,mix_sample_rate:96000};await probe();assert.equal(qualityContextKey(),first);
  snapshot={...snapshot,os_sample_rate:96000};await probe();assert.notEqual(qualityContextKey(),first);
  window.MusicCoreDesktop.snapshot=async()=>{throw Error('unplugged');};await probe();
  assert.equal(browserContext().route_verified,false);assert.equal(browserContext().os_sample_rate,undefined);
  delete globalThis.window;
});
