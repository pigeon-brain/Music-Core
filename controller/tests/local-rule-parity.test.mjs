import 'fake-indexeddb/auto';
import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {readFile} from 'node:fs/promises';
import {fileURLToPath} from 'node:url';
import {createHash} from 'node:crypto';
const built=await build({entryPoints:[fileURLToPath(new URL('../src/api/localRules.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {rulePredicate,normalizeRuleText}=await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].contents).toString('base64')}`);
const fixture=JSON.parse(await readFile(new URL('./fixtures/rule-parity.json',import.meta.url),'utf8'));
for(const row of fixture.cases)test(`Core parity: ${row.name}`,()=>{
  const predicate=rulePredicate(row.rule,Date.parse(fixture.at));
  const track={id:'test',metadata:row.metadata,user_tags:row.user_tags,available:true};
  if(row.error)assert.throws(()=>predicate(track));
  else assert.equal(predicate(track),row.expected,`Core tri-state=${row.result}`);
});
test('Unicode 15.1: every scalar normalizes and casefolds exactly like Core',()=>{
  const hash=createHash('sha256'),header=Buffer.alloc(8);
  for(let cp=0;cp<=0x10ffff;cp++){
    if(cp>=0xd800&&cp<=0xdfff)continue;
    const text=Buffer.from(normalizeRuleText(String.fromCodePoint(cp)));
    header.writeUInt32BE(cp,0);header.writeUInt32BE(text.length,4);hash.update(header);hash.update(text);
  }
  assert.equal(hash.digest('hex'),fixture.scalar_normalization_sha256);
});
test('Unicode 15.1: official normalization sequences match Core casefold',async()=>{
  const data=JSON.parse(await readFile(new URL('./fixtures/rule-normalization-15.1.json',import.meta.url),'utf8'));
  const hash=createHash('sha256'),length=Buffer.alloc(4);
  for(const input of data.inputs){const bytes=Buffer.from(normalizeRuleText(input));length.writeUInt32BE(bytes.length);hash.update(length);hash.update(bytes);}
  assert.equal(hash.digest('hex'),data.core_sha256);
});
test('predicate remains a boolean for actual indexed pages and reservoir selection',async()=>{
  const storeBundle=await build({entryPoints:[fileURLToPath(new URL('../src/api/playerStore.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
  const {PlayerStore}=await import(`data:text/javascript;base64,${Buffer.from(storeBundle.outputFiles[0].contents).toString('base64')}`);
  const store=new PlayerStore(crypto.randomUUID()),generation=crypto.randomUUID();
  const tracks=[{}, {genre:'Pop'}, {genre:'Rock'}].map((metadata,i)=>({id:String(i),metadata,user_tags:{},available:true}));
  const rule={kind:'not',children:[{kind:'condition',field:'genre',op:'eq',value:'Rock'}]};
  try{await store.indexTracks(generation,tracks);assert.deepEqual((await store.catalogPage(generation,{rule})).items.map(t=>t.id),['1']);assert.deepEqual((await store.catalogSample(generation,rule,10)).items.map(t=>t.id),['1']);}
  finally{await store.clearIndex(generation);}
});
