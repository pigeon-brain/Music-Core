import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import ts from 'typescript';
const code=ts.transpileModule(await readFile(new URL('../src/playlistFilesModel.ts',import.meta.url),'utf8'),{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
const {initialChoices,importRequest,readPlaylistFile,PLAYLIST_FILE_LIMIT}=await import(`data:text/javascript;base64,${Buffer.from(code).toString('base64')}`);
const preview={revision:'r',items:[{status:'matched',candidates:['a']},{status:'ambiguous',candidates:['a','b']},{status:'unavailable',candidates:['c']},{status:'matched',candidates:['a']}]};
test('file choices retain duplicate and missing originals and never guess ambiguous matches',()=>{
 const choices=initialChoices(preview);assert.deepEqual(choices,['a',null,'c','a']);
 assert.throws(()=>importRequest({},preview,choices,'List','owner',false),/제외/);
 const request=importRequest({mappings:[]},preview,choices,' List ','owner',true),body=JSON.stringify(request);
 choices[0]='changed';preview.items[0].candidates[0]='changed';assert.equal(JSON.stringify(request),body);
 assert.equal(request.name,'List');assert.equal(request.user_id,'owner');assert.equal(request.choices[3],'a');
 assert.notEqual(request.operation_id,request.playlist_id);
 assert.throws(()=>importRequest({},preview,[],'List','owner',true),/한 곡/);
});
test('file reads preserve bytes for server-selected encoding and reject large files before reading',async()=>{
 const raw=Uint8Array.from([255,254,65,0,13,0,10,0]);const result=await readPlaylistFile(new File([raw],'legacy.m3u'));
 assert.equal(result.name,'legacy.m3u');assert.deepEqual(Buffer.from(result.content_base64,'base64'),Buffer.from(raw));
 let read=false;await assert.rejects(readPlaylistFile({size:PLAYLIST_FILE_LIMIT+1,arrayBuffer(){read=true;}}),/2MiB/);assert.equal(read,false);
});
