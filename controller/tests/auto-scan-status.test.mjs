import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {createRequire} from 'node:module';
import {fileURLToPath} from 'node:url';
const result=await build({stdin:{contents:`import React from 'react';import {renderToStaticMarkup} from 'react-dom/server';import Notice from './src/AutoScanStatus';export const render=value=>renderToStaticMarkup(React.createElement(Notice,{value}));`,resolveDir:fileURLToPath(new URL('..',import.meta.url)),loader:'tsx'},bundle:true,write:false,platform:'node',format:'cjs'});
const module={exports:{}};new Function('require','module','exports',result.outputFiles[0].text)(createRequire(import.meta.url),module,module.exports);
const {render}=module.exports;
test('paused auto scan explains manual recovery without claiming execution',()=>{
 const html=render({status:'paused',consecutive_failures:3,failure_limit:3,reason:'failure_limit'});
 assert.match(html,/자동 스캔 일시 정지/);assert.match(html,/연속 실패 3회/);assert.match(html,/수동 스캔은 계속 사용할 수/);
 assert.doesNotMatch(html,/다음 확인 예정/);
});
test('missing or unknown state never implies readiness or leaks server reason',()=>{
 assert.equal(render(undefined),'');
 const html=render({status:'__proto__',reason:'private-error',consecutive_failures:-1});
 assert.match(html,/확인할 수 없습니다/);assert.doesNotMatch(html,/private-error|연속 실패|자동 스캔 대기/);
});
test('only valid waiting times are displayed',()=>{
 assert.doesNotMatch(render({status:'waiting',next_at:'bad'}),/Invalid Date|다음 확인 예정/);
 assert.match(render({status:'waiting',next_at:'2026-01-01T00:00:00Z'}),/다음 확인 예정/);
 assert.doesNotMatch(render({status:'paused',next_at:'2026-01-01T00:00:00Z'}),/다음 확인 예정/);
});
