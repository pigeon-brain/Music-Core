import test from 'node:test';import assert from 'node:assert/strict';import {build} from 'esbuild';import {createRequire} from 'node:module';import React from 'react';import {renderToStaticMarkup} from 'react-dom/server';
const bundle=await build({entryPoints:['src/TrackAnalysis.tsx'],bundle:true,write:false,platform:'node',format:'cjs',jsx:'automatic',external:['react','react/jsx-runtime'],loader:{'.css':'empty'}});const mod={exports:{}};new Function('require','module','exports',bundle.outputFiles[0].text)(createRequire(import.meta.url),mod,mod.exports);const {trackAnalysisEvidence:read,TrackAnalysisSummary:View}=mod.exports;
const track={asset_id:'one',state:'analysis_data_present',revision_verified:false};const data={provider:'audiomuse',scope:'tracks',tracks:[track]};
test('only exact single-track evidence is accepted and stronger revision claims fail closed',()=>{assert.deepEqual(read(data,'one'),track);for(const candidate of [{...data,scope:'engine'},{...data,tracks:[track,track]},{...data,tracks:[{...track,revision_verified:true}]},{...data,tracks:[{...track,state:'complete'}]}])assert.equal(read(candidate,'one'),null);assert.equal(read(data,'other'),null);});
test('presence never claims the current file is analyzed or that the recommendation index is ready',()=>{const html=renderToStaticMarkup(React.createElement(View,{value:track}));assert.match(html,/분석 데이터 확인됨/);assert.match(html,/현재 원본 파일과 일치하는 분석인지/);assert.match(html,/추천 목록에 반영됐는지는 아직 확인되지 않았습니다/);});
test('absence is not labeled failed or queued and provider raw reasons never appear',()=>{const html=renderToStaticMarkup(React.createElement(View,{value:{...track,state:'unconfirmed'}}));assert.match(html,/단정할 수 없습니다/);const error=renderToStaticMarkup(React.createElement(View,{value:{...track,state:'unavailable',reason:'private-provider-detail'}}));assert.doesNotMatch(error,/private-provider-detail/);});

test('current and previous revision are rendered only with consistent evidence',()=>{
 const current={...track,state:'current_revision',revision_verified:true};
 const older={...track,state:'previous_revision'};
 assert.deepEqual(read({...data,tracks:[current]},'one'),current);
 assert.deepEqual(read({...data,tracks:[older]},'one'),older);
 assert.equal(read({...data,tracks:[{...current,revision_verified:false}]},'one'),null);
 assert.match(renderToStaticMarkup(React.createElement(View,{value:current})),/현재 원본 분석 확인됨/);
 assert.match(renderToStaticMarkup(React.createElement(View,{value:older})),/이전 원본 분석 데이터/);
});
