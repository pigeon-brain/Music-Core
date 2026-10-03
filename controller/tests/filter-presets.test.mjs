import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const built=await build({entryPoints:[fileURLToPath(new URL('../src/filterPresetModel.ts',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
const {applyFilter,filterOperation}=await import(`data:text/javascript;base64,${Buffer.from(built.outputFiles[0].contents).toString('base64')}`);
const leaf=()=>({kind:'condition',field:'genre',op:'contains',value:'Rock'});
test('applied filters are independent copies, including both branches of AND and OR',()=>{
  for(const mode of ['replace','all','any']){
    const current=leaf(),saved={kind:'not',children:[leaf()]},result=applyFilter(current,saved,mode),snapshot=structuredClone(result);
    saved.children[0].value='Changed';current.value='Changed';assert.deepEqual(result,snapshot);
    if(mode!=='replace'){assert.equal(result.kind,mode);assert.equal(result.children.length,2);}
  }
});
test('combining individually valid filters refuses an oversized or too deep result without altering inputs',()=>{
  let deep=leaf();for(let i=0;i<8;i++)deep={kind:'not',children:[deep]};
  const wide={kind:'all',children:Array.from({length:99},leaf)},before=JSON.stringify(wide);
  assert.throws(()=>applyFilter(leaf(),wide,'all'),/100/);assert.throws(()=>applyFilter(leaf(),deep,'any'),/8/);
  assert.deepEqual(applyFilter(leaf(),wide,'replace'),wide);assert.equal(JSON.stringify(wide),before);
});
test('uncertain-save retries keep the operation identity and serialized original rule',()=>{
  const save={name:' Filter ',rule:leaf()},operation=filterOperation('id','owner','op',4,save),payload=operation.payload;
  save.name='Changed';save.rule.value='Changed';assert.equal(operation.payload,payload);
  assert.deepEqual(JSON.parse(payload),{user_id:'owner',operation_id:'op',expected_version:4,name:'Filter',rule:leaf()});
  assert.deepEqual(filterOperation('id','owner','delete-op',5),{id:'id',method:'DELETE',payload:JSON.stringify({user_id:'owner',operation_id:'delete-op',expected_version:5})});
});
