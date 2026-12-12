import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
const compiled=await build({entryPoints:['src/smartPreview.ts','src/ruleValidation.ts'],outdir:'out',bundle:true,write:false,platform:'node',format:'cjs'});
const load=name=>{const module={exports:{}};new Function('require','module','exports',compiled.outputFiles.find(f=>f.path.endsWith('/'+name+'.js')).text)(createRequire(import.meta.url),module,module.exports);return module.exports;};
const {smartPreviewQuery,smartStarters,validSmartLimit}=load('smartPreview'),{ruleError}=load('ruleValidation');
test('preview pages use the saved cap and playlist ordering rather than UI page size',()=>{
 const rule=smartStarters[0].rule;
 assert.deepEqual(smartPreviewQuery(rule,'total_play_count',15,10,10),{query:'',rule,sort_by:'total_play_count',descending:true,include_unavailable:false,offset:10,limit:5});
 assert.equal(smartPreviewQuery(rule,'title',3,0,100).limit,3);
 for(const value of [0,-1,1.5,NaN,Infinity,5001]){assert.equal(validSmartLimit(value),false);assert.throws(()=>smartPreviewQuery(rule,'title',value,0,10));}
});
test('starter examples use existing supported rules including never-played favorites',()=>{
 for(const example of smartStarters)assert.equal(ruleError(example.rule),'');
 const favorites=smartStarters[1].rule;assert.equal(favorites.children[1].kind,'any');assert.equal(favorites.children[1].children[1].op,'missing');
});
