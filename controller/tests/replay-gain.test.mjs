import test from 'node:test';import assert from 'node:assert/strict';import {build} from 'esbuild';
const bundle=await build({entryPoints:['src/playback/replayGain.ts'],bundle:true,platform:'node',format:'esm',write:false});
const {replayGainMultiplier:gain,validateReplayGain}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
test('ReplayGain applies attenuation, album level and safe peak-limited amplification',()=>{
 assert.ok(Math.abs(gain({replaygain_track_gain:'-6 dB'},{mode:'track',preamp:0})-10**(-6/20))<1e-10);
 assert.equal(gain({replaygain_track_gain:'+6 dB'},{mode:'track',preamp:0}),1,'no measured peak: no amplification');
 assert.equal(gain({replaygain_track_gain:'+6 dB',replaygain_track_peak:.8},{mode:'track',preamp:0}),1.25);
 const album={replaygain_track_gain:'-10 dB',replaygain_album_gain:'-3 dB',replaygain_album_peak:1.1};assert.equal(gain(album,{mode:'album',preamp:0}),10**(-3/20));
 assert.equal(gain(album,{mode:'off',preamp:12}),1);assert.equal(gain({},{mode:'track',preamp:-12}),1);
 assert.equal(gain({replaygain_track_gain:'-3 dB'},{mode:'album',preamp:0}),10**(-3/20));
 for(const value of ['NaN','Infinity','6 evil','1e300','999 dB',null])assert.equal(gain({replaygain_track_gain:value},{mode:'track',preamp:0}),1);
 assert.throws(()=>validateReplayGain({mode:'track',preamp:Infinity}));
});
