const test=require('node:test'),assert=require('node:assert/strict');
const {preferences}=require('../legacy-storage.cjs');
test('origin migration copies existing player preferences without credentials or unrelated storage',()=>{
 const copied=preferences({'music-core.volume':'0','music-core.stream-profile':'saved-profile','music-core.album-view':'list','core-token':'secret','other':'value','music-core-player-layout':'x'.repeat(17000)});
 assert.deepEqual(copied,{'music-core.volume':'0','music-core.stream-profile':'saved-profile','music-core.album-view':'list'});
});
