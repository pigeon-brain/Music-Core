import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
import {fileURLToPath} from 'node:url';
const result=await build({stdin:{contents:`import React from 'react';import {renderToStaticMarkup} from 'react-dom/server';import Notice from './src/ScanFailureNotice';export const render=code=>renderToStaticMarkup(React.createElement(Notice,{code}));`,resolveDir:fileURLToPath(new URL('..',import.meta.url)),loader:'tsx'},bundle:true,write:false,platform:'node',format:'cjs'});
const module={exports:{}};new Function('require','module','exports',result.outputFiles[0].text)(createRequire(import.meta.url),module,module.exports);
const {render}=module.exports;
test('failure guidance distinguishes authentication, permission, and temporary connection failures',()=>{
 assert.match(render('authentication'),/인증이 거부/);assert.match(render('permission'),/권한이 없습니다/);
 assert.match(render('timeout'),/응답 시간이 초과/);assert.match(render('connection'),/연결하지 못했습니다/);
 assert.doesNotMatch(render('timeout'),/자동.*재시도/);
});
test('storage changes and interrupted scans are not described as deleted files',()=>{
 assert.match(render('storage_unavailable'),/파일 삭제로 판단하지 않습니다/);
 assert.match(render('source_changed'),/검증 후 연결/);assert.match(render('interrupted'),/중단/);
});
test('unknown and prototype keys produce safe generic guidance, never upstream text',()=>{
 for(const code of ['sensitive-upstream-detail','__proto__','constructor']){
  const html=render(code);assert.match(html,/role="alert"/);assert.match(html,/원인이 확인되지 않은 오류/);assert.doesNotMatch(html,new RegExp(code));
 }
});
