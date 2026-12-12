import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
const result=await build({entryPoints:[fileURLToPath(new URL('../src/ArtistSplit.tsx',import.meta.url))],bundle:true,write:false,platform:'node',format:'esm',loader:{'.css':'empty'}});
const {suggestArtistSplit}=await import(`data:text/javascript;base64,${Buffer.from(result.outputFiles[0].contents).toString('base64')}`);
test('Japanese credits split only outside ASCII, fullwidth and nested brackets',()=>{
 const names=['タイキシャトル(CV.大坪由佳)','グラスワンダー（CV.前田玲奈、別名［旧名］）','A (CV. Someone (alias, two))'];
 assert.deepEqual(suggestArtistSplit(names.join('、')),names);
 assert.deepEqual(suggestArtistSplit(names.join('，'),'，'),names);
});
test('manual comma/slash/ampersand preserve delimiters inside credits',()=>{
 for(const separator of [',','/','&','、']){
  const names=[`A (CV. B${separator}C)`,`D（CV. E${separator}F）`];
  assert.deepEqual(suggestArtistSplit(names.join(separator),separator),names);
 }
 assert.deepEqual(suggestArtistSplit('AC/DC with B feat. C; D, E & F'),['AC/DC with B','C','D, E & F']);
 assert.deepEqual(suggestArtistSplit('Earth, Wind & Fire'),['Earth, Wind & Fire']);
 assert.deepEqual(suggestArtistSplit('A＆B & C（旧名 X＆Y）','&'),['A','B','C（旧名 X＆Y）']);
 assert.deepEqual(suggestArtistSplit('A＆B'),['A＆B']);
});
test('unbalanced or mismatched parentheses never suggest a destructive partial split',()=>{
 for(const name of ['A, B (CV. C, D','A), B','A（CV. B), C','A, B [C'])assert.deepEqual(suggestArtistSplit(name),[name]);
 assert.deepEqual(suggestArtistSplit('A、 A、B'),['A','B']);assert.deepEqual(suggestArtistSplit(''),[]);
});

test('compact dotted feature credits agree with Core while ambiguous names stay literal',()=>{
 assert.deepEqual(suggestArtistSplit('Singer feat.Guest'),['Singer','Guest']);
 assert.deepEqual(suggestArtistSplit('Singer ft.ゲスト'),['Singer','ゲスト']);
 assert.deepEqual(suggestArtistSplit('Singer feat.Guest (alias, another)'),['Singer','Guest (alias, another)']);
 for(const name of ['STEINS;GATE','AC/DC','Earth, Wind & Fire','A&B','A featuringB'])assert.deepEqual(suggestArtistSplit(name),[name]);
});

test('incomplete automatic feature credits keep the original name',()=>{
 for(const name of ['A feat.','A feat.B feat.','A feat.、B','A feat.B; '])assert.deepEqual(suggestArtistSplit(name),[name.trim()]);
});
