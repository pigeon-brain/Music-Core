import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle = await build({stdin:{contents:"export * from './src/lyricsWindow'",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {decodeLyrics, lyricParagraphs, lyricWindow,lyricSeekTime} = await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
const lyrics = {synced:true,text:'lyrics',lines:Array.from({length:10},(_,i)=>({time:i*10,text:String(i)}))};
test('five paragraphs follow playback and clamp at the start and end',()=>{
  const paragraphs=lyricParagraphs(lyrics);
  assert.deepEqual(lyricWindow(paragraphs,45),{active:4,start:2,items:paragraphs.slice(2,7)});
  assert.equal(lyricWindow(paragraphs,-1).items.length,5);
  assert.equal(lyricWindow(paragraphs,200).start,5);
  assert.equal(lyricWindow(paragraphs,12).active,1);
  assert.equal(lyricWindow([],0).items.length,0);
  assert.equal(lyricWindow(paragraphs.slice(0,3),0).items.length,3);
});
test('same-time original and translation share a paragraph',()=>{
  const paragraphs=lyricParagraphs({...lyrics,lines:[{time:0,text:'Original'},{time:0,text:'번역'},{time:5,text:'Next'}]});
  assert.deepEqual(paragraphs,[{time:0,text:'Original\n번역'},{time:5,text:'Next'}]);
  assert.equal(lyricWindow(paragraphs,3).active,0);
});
test('untimed lyrics preserve paragraphs without inventing playback timestamps',()=>{
  const paragraphs=lyricParagraphs({synced:false,text:'First\r\nSecond\r\n\r\nThird',lines:[]});
  assert.deepEqual(paragraphs,[{text:'First\nSecond'},{text:'Third'}]);
  assert.equal(lyricWindow(paragraphs,50).active,-1);
  assert.equal(lyricParagraphs({synced:false,text:'',lines:[]}).length,0);
});
test('timestamps are sorted and invalid rows never produce seek buttons',()=>{
 const p=lyricParagraphs({...lyrics,lines:[{time:10,text:'Later'},{time:0,text:'First'},{time:0,text:'Translation'},{time:NaN,text:'bad'},{time:-1,text:'bad'}]});
 assert.deepEqual(p,[{time:0,text:'First\nTranslation'},{time:10,text:'Later'}]);
 assert.equal(lyricWindow(p,9).active,0);assert.equal(lyricWindow(p,10).active,1);
});
test('offset-adjusted seek lands on the same highlighted lyric and clamps duration',()=>{
 const p=lyricParagraphs(lyrics);const target=lyricSeekTime(40,1.2,100);
 assert.equal(target,41.2);assert.equal(lyricWindow(p,target-1.2).active,4);
 assert.equal(lyricSeekTime(0,-2),0);assert.equal(lyricSeekTime(99,2,100),100);assert.equal(lyricSeekTime(NaN,0),null);
});
test('missing and unusable lyrics payloads are distinguished from a valid empty response',()=>{
 const empty={source:null,synced:false,text:'',lines:[]};
 assert.deepEqual(decodeLyrics(empty),empty);
 for(const payload of [null, [], {}, {text:[]}, {synced:true,text:'',lines:[null]}, {synced:true,text:'',lines:null}]) {
  assert.equal(decodeLyrics(payload),null);
 }
});
test('valid timed lines survive malformed rows and plain lyrics survive a damaged timeline',()=>{
 const mixed=decodeLyrics({source:'sidecar',synced:true,lines:[null,{time:-1,text:'negative'},{time:NaN,text:'invalid'},
  {time:'2',text:'invalid'},{time:5,text:null},{time:2,text:'Second'},{time:0,text:'First'},{time:0,text:'번역'}]});
 assert.equal(mixed.synced,true);
 assert.deepEqual(lyricParagraphs(mixed),[{time:0,text:'First\n번역'},{time:2,text:'Second'}]);
 const plain=decodeLyrics({source:'sidecar',synced:true,text:'가사',lines:[{time:'1',text:'가사'}]});
 assert.equal(plain.synced,false);
 assert.deepEqual(lyricParagraphs(plain),[{text:'가사'}]);
 assert.deepEqual(lyricParagraphs(decodeLyrics({text:'이전 형식'})),[{text:'이전 형식'}]);
});
