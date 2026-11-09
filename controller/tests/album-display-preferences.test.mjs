import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/displayPreferences';export * from './src/useAlbumGridZoom';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false,loader:{'.css':'empty'}});
const {normalizeAlbumView,normalizeArtistView,readArtistView,setArtistView,normalizeAlbumCoverSize,readAlbumCoverSize,setAlbumCoverSize,albumCoverSizeAfterWheel,attachAlbumGridZoom}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);

test('album view defaults to stack and retains saved grid, compact, and list choices',()=>{
  for(const value of [undefined,null,'unknown'])assert.equal(normalizeAlbumView(value),'stack');
  for(const value of ['grid','compact'])assert.equal(normalizeAlbumView(value),'grid');
  assert.equal(normalizeAlbumView('list'),'list');assert.equal(normalizeAlbumView('stack'),'stack');
});

test('artist view defaults to grid and its saved choice preserves album disc stacks',()=>{
  const data=new Map([['music-core.album-view','stack']]);
  globalThis.localStorage={getItem:k=>data.get(k)??null,setItem:(k,v)=>data.set(k,v)};globalThis.window=new EventTarget();
  try {
    assert.equal(readArtistView(),'grid');
    setArtistView('list');assert.equal(readArtistView(),'list');
    setArtistView('grid');assert.equal(readArtistView(),'grid');
    assert.equal(data.get('music-core.album-view'),'stack');
    for(const value of [undefined,null,'stack','compact','unknown'])assert.equal(normalizeArtistView(value),'grid');
    assert.equal(normalizeArtistView('list'),'list');
  } finally {delete globalThis.localStorage;delete globalThis.window;}
});

test('cover zoom bounds sizes and supports pixel, line, and page wheels',()=>{
  assert.equal(normalizeAlbumCoverSize('240'),240);
  for(const value of [null,undefined,'',NaN,Infinity,'invalid'])assert.equal(normalizeAlbumCoverSize(value),200);
  assert.equal(normalizeAlbumCoverSize(1),120);assert.equal(normalizeAlbumCoverSize(900),300);
  assert.equal(albumCoverSizeAfterWheel(200,-120),218);assert.equal(albumCoverSizeAfterWheel(200,120),182);
  assert.ok(albumCoverSizeAfterWheel(200,-1,1)>200);assert.equal(albumCoverSizeAfterWheel(200,-1,2),224);
  assert.equal(albumCoverSizeAfterWheel(120,120),120);assert.equal(albumCoverSizeAfterWheel(300,-120),300);
});

test('Ctrl wheel is intercepted only on the cover grid and cleanup restores browser handling',()=>{
  const data=new Map(),grid=new EventTarget(),outside=new EventTarget(),events=new EventTarget();
  globalThis.localStorage={getItem:k=>data.get(k)??null,setItem:(k,v)=>data.set(k,v)};globalThis.window=events;
  events.matchMedia=()=>({matches:false});
  const wheel=(ctrlKey,deltaY)=>{const e=new Event('wheel',{cancelable:true});Object.assign(e,{ctrlKey,deltaY,deltaMode:0});return e;};
  const cleanup=attachAlbumGridZoom(grid);
  const normal=wheel(false,120);grid.dispatchEvent(normal);assert.equal(normal.defaultPrevented,false);assert.equal(readAlbumCoverSize(),200);
  const elsewhere=wheel(true,-120);outside.dispatchEvent(elsewhere);assert.equal(elsewhere.defaultPrevented,false);assert.equal(readAlbumCoverSize(),200);
  const zoom=wheel(true,-120);grid.dispatchEvent(zoom);assert.equal(zoom.defaultPrevented,true);assert.equal(readAlbumCoverSize(),218);assert.equal(data.get('music-core.album-cover-size'),'218');
  setAlbumCoverSize(240);assert.equal(readAlbumCoverSize(),240);
  cleanup();const detached=wheel(true,-120);grid.dispatchEvent(detached);assert.equal(detached.defaultPrevented,false);assert.equal(readAlbumCoverSize(),240);
  delete globalThis.localStorage;delete globalThis.window;
});
