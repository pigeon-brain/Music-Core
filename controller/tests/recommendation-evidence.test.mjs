import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
import React from 'react';
import {renderToStaticMarkup} from 'react-dom/server';
const result=await build({entryPoints:['src/RecommendationEvidence.tsx'],bundle:true,write:false,platform:'node',format:'cjs',jsx:'automatic',external:['react','react/jsx-runtime']});
const mod={exports:{}};new Function('require','module','exports',result.outputFiles[0].text)(createRequire(import.meta.url),mod,mod.exports);
const render=(method,similarity,reason='선택한 조건')=>renderToStaticMarkup(React.createElement(mod.exports.default,{method,similarity,reason}));
test('metadata fallback and ordinary selections never claim acoustic similarity',()=>{
  assert.match(render('metadata',0.9),/아티스트·장르 기반 · 음향 분석 대체/);
  for(const method of ['metadata','playlist','library','unknown'])assert.doesNotMatch(render(method,0.9),/음향 유사도/);
  assert.match(render('unknown',null),/추천 근거 미확인/);
  assert.match(render('playlist',null),/재생목록에서 선택/);
  assert.match(render('library',null),/라이브러리에서 선택/);
});
test('only bounded finite acoustic scores are displayed while reasons are preserved safely',()=>{
  assert.match(render('sonic',0.875),/음향 분석 · 음향 유사도 87.5% · 선택한 조건/);
  for(const score of [null,NaN,Infinity,-0.1,1.1,'0.5'])assert.doesNotMatch(render('sonic',score),/음향 유사도/);
  assert.match(render('sonic',0),/0.0%/);assert.match(render('sonic',1),/100.0%/);
  assert.match(render('metadata',null,'<script>'),/&lt;script&gt;/);
});
