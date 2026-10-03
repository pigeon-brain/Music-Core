import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';

const built=await build({entryPoints:[fileURLToPath(new URL('../src/offlinePlaylist.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {newDraft,documentDraft,draftError}=await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].contents).toString('base64')}`);
test('smart offline documents retain rule, ordering and limit while legacy static payloads keep their shape',()=>{
  const smart={...newDraft('SMART'),name:'조건',sort_by:'year',limit:23};
  assert.equal(draftError(smart),'');assert.deepEqual(documentDraft({...smart,version:9}),smart);
  const staticDraft={name:'중복',entries:['a','b','a']};
  assert.deepEqual(documentDraft({...staticDraft,kind:'STATIC',version:3,rule:null,sort_by:'title',limit:100}),staticDraft);
});
test('offline validation rejects invalid rule semantics, depth, node count and unsupported sort before storage',()=>{
  const base={...newDraft('SMART'),name:'Rules'};
  const leaf={kind:'condition',field:'year',op:'gte',value:2020};
  let deep=leaf;for(let i=0;i<9;i++)deep={kind:'not',children:[deep]};
  for(const patch of [{limit:0},{limit:2.5},{sort_by:'random'},{entries:['a']},{rule:deep},
    {rule:{kind:'all',children:Array(100).fill(leaf)}},{rule:{...leaf,value:true}},{rule:{...leaf,value:Infinity}},
    {rule:{kind:'not',children:[]}},{rule:{kind:'condition',field:'added_at',op:'older_than_days',value:-1}},
    {rule:{kind:'condition',field:'title',op:'contains',value:'a'.repeat(501)}}])assert.notEqual(draftError({...base,...patch}),'',JSON.stringify(patch));
  assert.equal(draftError({...base,rule:{kind:'all',children:Array(99).fill(leaf)}}),'');
  assert.equal(draftError({...base,rule:{kind:'condition',field:'user.기분',op:'eq',value:'차분'}}),'');
});
