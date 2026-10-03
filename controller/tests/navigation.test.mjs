import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const compiled = await build({entryPoints:[fileURLToPath(new URL('../src/navigation.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {ScreenHistory} = await import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
function setup(){
  const states=[null];let at=0,listener,backCalls=0,current={page:'home',query:'',scroll:0},canBack=false;
  const port={replace:s=>states[at]=s,push:s=>{states.splice(++at,states.length,s)},back:()=>{backCalls++},listen:l=>{listener=l;return()=>listener=null}};
  const nav=new ScreenHistory(port,()=>current,v=>current=v,v=>canBack=v);
  return {nav,states,get current(){return current},get canBack(){return canBack},get calls(){return backCalls},
    edit:patch=>Object.assign(current,patch),pop:delta=>{at+=delta;listener?.(states[at])}};
}
test('Back and Forward restore real screens and their search/scroll state',()=>{
  const f=setup();f.nav.open({page:'albums',query:'',scroll:0});f.edit({query:'search',scroll:500});
  f.nav.open({page:'album',id:'a',query:'',scroll:0});assert.equal(f.nav.back(),true);f.pop(-1);
  assert.deepEqual(f.current,{page:'albums',query:'search',scroll:500});f.pop(1);assert.equal(f.current.id,'a');
});
test('choosing a menu destination replaces the overlay without leaving a ghost menu',()=>{
  const f=setup();f.nav.open({page:'home',menu:true},true);f.nav.open({page:'artists',menu:false});
  assert.equal(f.states.length,2);f.nav.back();f.pop(-1);assert.equal(f.current.page,'home');assert.ok(!f.current.menu);
});
test('detail and menu close before navigating underneath; repeated Back is serialized',()=>{
  const f=setup();f.nav.open({page:'album'});f.nav.open({page:'album',detail:'track'},true);
  f.nav.back();f.nav.back();assert.equal(f.calls,1);f.pop(-1);assert.deepEqual(f.current,{page:'album'});
  f.nav.back();f.pop(-1);assert.equal(f.canBack,false);assert.equal(f.nav.back(),false);
});
test('history contains no screen data; reset discards old account snapshots',()=>{
  const f=setup();f.nav.open({page:'playlist',privateTitle:'private',rule:{value:'x'}});
  assert.ok(!JSON.stringify(f.states).includes('private'));f.nav.reset({page:'home'});
  assert.equal(f.nav.back(),false);f.pop(-1);assert.deepEqual(f.current,{page:'home'});
});
test('branching after Back drops abandoned forward screens',()=>{
  const f=setup();f.nav.open({page:'albums'});f.nav.open({page:'album',id:'a'});f.nav.back();f.pop(-1);
  f.nav.open({page:'artists'});assert.equal(f.states.length,3);assert.equal(f.current.page,'artists');
});

test('expanded player Back restores the exact underlying album and scroll; Forward opens it again',()=>{
  const f=setup(); f.nav.open({page:'album',id:'album-a',query:'search',scroll:670,playerOpen:false});
  f.nav.open({...f.current,playerOpen:true},true);
  f.nav.back(); f.pop(-1);
  assert.deepEqual(f.current,{page:'album',id:'album-a',query:'search',scroll:670,playerOpen:false});
  f.pop(1);assert.equal(f.current.playerOpen,true);
});
test('opening the player from the mobile menu replaces only that menu entry',()=>{
  const f=setup();f.nav.open({page:'library',scroll:380});
  f.nav.open({...f.current,menu:true},true);
  f.nav.open({...f.current,menu:false,playerOpen:true},true,true);
  assert.equal(f.states.length,3);f.nav.back();f.pop(-1);
  assert.deepEqual(f.current,{page:'library',scroll:380});
});
test('settings opened from the player return to the player, then the underlying album',()=>{
  const f=setup();f.nav.open({page:'album',id:'a',scroll:480,playerOpen:false});
  f.nav.open({...f.current,playerOpen:true},true);
  f.nav.open({page:'player-settings',scroll:0,playerOpen:false},false,false,true);
  f.nav.back();f.pop(-1);assert.equal(f.current.playerOpen,true);assert.equal(f.current.id,'a');
  f.nav.back();f.pop(-1);assert.deepEqual(f.current,{page:'album',id:'a',scroll:480,playerOpen:false});
});
