import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
import React from 'react';
import {renderToStaticMarkup} from 'react-dom/server';
const result=await build({entryPoints:['src/SmartStoragePreview.tsx'],bundle:true,write:false,platform:'node',format:'cjs',jsx:'automatic',external:['react','react/jsx-runtime']});
const mod={exports:{}};new Function('require','module','exports',result.outputFiles[0].text)(createRequire(import.meta.url),mod,mod.exports);
const {default:View,validSelectionStorage:valid}=mod.exports;
test('unknown file sizes stay explicit instead of claiming complete or incremental storage',()=>{
 const value={selected_count:3,known_bytes:'2097152',unknown_count:1};assert.equal(valid(value),true);
 const html=renderToStaticMarkup(React.createElement(View,{value,loading:false}));assert.match(html,/2 MiB/);assert.match(html,/1곡 크기 미확인/);assert.match(html,/추가로 필요한 공간은 달라집니다/);
});
test('unsupported and loading estimates never display zero as known size',()=>{
 assert.match(renderToStaticMarkup(React.createElement(View,{value:null,loading:false})),/확인할 수 없습니다/);
 assert.match(renderToStaticMarkup(React.createElement(View,{value:null,loading:true})),/확인하는 중/);
 for(const value of [{selected_count:1,known_bytes:'NaN',unknown_count:0},{selected_count:1,known_bytes:'2',unknown_count:2},{selected_count:0,known_bytes:'2',unknown_count:0},{selected_count:2,known_bytes:2,unknown_count:0}])assert.equal(valid(value),false);
 assert.equal(valid({selected_count:2,known_bytes:'900719925474099300',unknown_count:0}),true);
});
