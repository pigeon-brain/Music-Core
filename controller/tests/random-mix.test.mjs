import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
globalThis.window={};
const bundle=await build({stdin:{contents:"export * from './src/homeMix';export * from './src/titleExclusionRules';export * from './src/api/localRules';export * from './src/ruleValidation';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {homeTrackMix,homeAlbumMix,withTitleExclusions,splitTitleExclusions,vocalVersionTerms,rulePredicate,ruleError}=await import('data:text/javascript;base64,'+Buffer.from(bundle.outputFiles[0].contents).toString('base64'));
const track=(id,title=id,disc=1,number=1)=>({id,available:true,metadata:{title,disc_number:disc,track_number:number},user_tags:{},library_id:'test'});

test('multiple literal exclusions preserve other rules and do not grow nesting on edits',()=>{
 const genre={kind:'condition',field:'genre',op:'eq',value:'Rock'};
 let rule=withTitleExclusions(genre,['off vocal','instrument']);
 for(let i=0;i<30;i++)rule=withTitleExclusions(rule,['off vocal','instrument','extra'+i]);
 assert.equal(ruleError(rule),'');assert.deepEqual(splitTitleExclusions(rule).rest,{kind:'all',children:[genre]});
 assert.equal(JSON.stringify(rule).split('"kind":"all"').length,2);
 rule=withTitleExclusions(null,['off vocal','instrument','%_']);
 const matches=['Song','Song OFF VOCAL','Song (ＯＦＦ ＶＯＣＡＬ)','Song instrumental','Song %_','Song 100%'].filter(title=>rulePredicate(rule)(track(title)));
 assert.deepEqual(matches,['Song','Song 100%']);
 assert.equal(withTitleExclusions(rule,[]),null);
});

test('vocal version preset adds one exclusion group without changing existing OR rules',()=>{
 const original={kind:'any',children:[
  {kind:'condition',field:'title',op:'contains',value:'song'},
  {kind:'condition',field:'title',op:'contains',value:'theme'},
 ]};
 const rule=withTitleExclusions(original,['OFF VOICE',...vocalVersionTerms]);
 assert.equal(ruleError(rule),'');
 assert.equal(splitTitleExclusions(rule).terms.length,vocalVersionTerms.length);
 assert.deepEqual(splitTitleExclusions(rule).rest.children,[original]);
 const titles=['Song','Theme','Another track','Song (OFF VOICE)','Theme [Off-Voice]','Song (Instrumental)',
  'Song INSTRUMENTAL','Theme ＯＦＦ　ＶＯＣＡＬ','Song (Off-Vocal)'];
 assert.deepEqual(titles.filter(title=>rulePredicate(rule)(track(title))),['Song','Theme']);
});

test('Core and direct track mixes receive the same title exclusions and selected count',async()=>{
 const rule=withTitleExclusions(null,['off vocal','instrumental']),calls=[];
 const api=async(path,method,body)=>{calls.push({path,body});return {items:path==='/discovery/preview'?[{track:track('vocal')}]:[track('vocal')]};};
 await homeTrackMix(api,false,rule,40);await homeTrackMix(api,true,rule,40);
 assert.deepEqual(calls[0].body.recipe.rule,rule);assert.equal(calls[0].body.recipe.count,40);
 assert.deepEqual(calls[1].body.rule,rule);assert.equal(calls[1].body.count,40);
});

test('album mode filters every album, preserves CD order and bounds simultaneous requests',async()=>{
 const rule=withTitleExclusions(null,['off vocal','instrument']),calls=[];let active=0,peak=0;
 const api=async(path,method,body)=>{
  calls.push({path,body});if(path.startsWith('/browse/'))return {items:Array.from({length:7},(_,i)=>({id:'album'+i}))};
  active++;peak=Math.max(peak,active);await new Promise(r=>setTimeout(r,5));active--;
  assert.deepEqual(body.rule,rule);
  const raw=[track(body.release_id+'b','Normal second disc',2,1),track(body.release_id+'off','OFF VOCAL'),track(body.release_id+'a','Normal first disc',1,1),track(body.release_id+'inst','Instrumental')];
  const items=raw.filter(rulePredicate(body.rule));return {items,total:items.length};
 };
 const items=await homeAlbumMix(api,{}, {count:7,rule});
 assert.equal(peak,3);assert.ok(calls[0].path.includes('limit=7'));assert.equal(items.length,14);
 assert.deepEqual(items.slice(0,4).map(t=>t.id),['album0a','album0b','album1a','album1b']);
 assert.equal(new Set(items.map(t=>t.release_id)).size,7);assert.ok(items.every(t=>!t.metadata.title.includes('VOCAL')));
 await assert.rejects(()=>homeAlbumMix(api,{}, {count:13}),/1~12/);
});

test('empty filtered albums cannot produce a replacement queue',async()=>{
 await assert.rejects(()=>homeAlbumMix(async path=>path.startsWith('/browse/')?{items:[{id:'empty'}]}:{items:[],total:0},{},{rule:withTitleExclusions(null,['off vocal'])}),/앨범이 없습니다/);
});
