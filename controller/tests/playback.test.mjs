import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
import {fileURLToPath} from 'node:url';
async function sourceModule(path) {
  const compiled=await build({entryPoints:[fileURLToPath(new URL(path,import.meta.url))],bundle:true,write:false,platform:'node',format:'esm'});
  return import(`data:text/javascript;base64,${Buffer.from(compiled.outputFiles[0].contents).toString('base64')}`);
}
const { BrowserEndpoint } = await sourceModule('../src/playback/BrowserEndpoint.ts');
const { mergeState, queueHint, playbackStatus } = await sourceModule('../src/playback/types.ts');
globalThis.location = {hostname:'127.0.0.1'};
const turn = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; };

class Audio extends EventTarget {
  paused = true; ended = false; readyState = 4; currentTime = 0; duration = 120; src = ''; error = null; denied = false;
  pause() { this.paused = true; }
  load() {}
  removeAttribute(key) { if (key === 'src') this.src = ''; }
  async play() { if (this.denied) throw new DOMException('gesture', 'NotAllowedError'); this.paused = false; }
}
function state(generation = 1) {
  return { id: 'session', version: generation, transport_revision: generation, seek_revision: generation, playback_id: `play-${generation}`,
    current_entry_id: 'entry', current: { id: 'entry', track:{metadata:{duration:120}} }, desired_state: 'playing', desired_position: 5, queue: [{ id: 'entry' }],
    output: { id: 'browser', generation, connected: true }, server_time: generation };
}
function claim(session, lease_seconds = 15) { return { session, lease_token: `lease-${session.output.generation}`, lease_seconds }; }
function ticket(s) { return { url: `/audio-${s.output.generation}`, playback_id: s.playback_id, entry_id: s.current_entry_id }; }

test('measured level is applied before playback and stays fixed through seek', async t => {
  const previousStorage = globalThis.localStorage;
  globalThis.localStorage = {getItem: key => key==='music-core.track-level-matching'?'true':null};
  t.after(() => {globalThis.localStorage=previousStorage;});
  const pending=deferred(), audio=new Audio(), s=state();
  s.current.track.id='asset';
  let measurements=0, tickets=0;
  const gains=[];
  const endpoint=new BrowserEndpoint(audio,async url => {
    if(url==='/assets/asset/track-level'){measurements++;return pending.promise;}
    if(url.endsWith('/ticket')){tickets++;return ticket(s);}
    return {session:s,lease_seconds:15};
  },'browser',()=>{},async()=>{},()=>{},()=>{},()=>false,value=>gains.push(value));
  t.after(()=>endpoint.dispose());
  endpoint.acceptClaim(claim(s),performance.now());
  await turn();
  assert.equal(tickets,0);
  assert.equal(audio.paused,true);
  await assert.rejects(endpoint.allowAudio(),/재생 준비/);
  pending.resolve({multiplier:.4});
  await turn();
  assert.equal(audio.paused,false);
  assert.deepEqual(gains,[.4]);
  endpoint.update({...s,transport_revision:2,seek_revision:2,desired_position:40});
  await turn();
  assert.equal(audio.currentTime,40);
  assert.equal(measurements,1);
  assert.deepEqual(gains,[.4]);
});

for (const supportsLevelReporting of [false, true]) {
  test(`track-level failure reports the right reason with capability ${supportsLevelReporting}`, async t => {
    const previousStorage = globalThis.localStorage;
    globalThis.localStorage = {getItem: key => key === 'music-core.track-level-matching' ? 'true' : null};
    const audio = new Audio(), reports = [], measurement = deferred();
    const s = {...state(), track_level_reporting: supportsLevelReporting};
    s.current.track.id = 'asset';
    let tickets = 0;
    const endpointErrors = [];
    const endpoint = new BrowserEndpoint(audio, async (url, _method, body) => {
      if (url.endsWith('/track-level')) return measurement.promise;
      if (url.endsWith('/ticket')) { tickets++; return ticket(s); }
      reports.push(body);
      return {session:s, lease_seconds:15};
    }, 'browser', () => {}, async () => {}, message => endpointErrors.push(message), () => {});
    t.after(() => { endpoint.dispose(); globalThis.localStorage = previousStorage; });
    endpoint.acceptClaim(claim(s), performance.now());
    await turn();
    assert.equal(reports.at(-1).state, 'loading');
    assert.equal(reports.at(-1).error, supportsLevelReporting ? 'track_level_pending' : null);
    measurement.reject(new Error('measurement unavailable'));
    await turn();
    assert.equal(reports.at(-1).state, 'error');
    assert.equal(reports.at(-1).error, supportsLevelReporting ? 'track_level_failed' : 'file_unavailable');
    assert.equal(endpointErrors.length, supportsLevelReporting ? 0 : 1);
    assert.equal(tickets, 0);
    assert.equal(audio.paused, true);
  });
}

test('upcoming level measurement leaves the current stream playing and queues only once', async t => {
  const previousStorage = globalThis.localStorage;
  globalThis.localStorage = {getItem: key => key === 'music-core.track-level-matching' ? 'true' : null};
  const audio = new Audio(), s = {...state(), prepared_transitions:true, track_level_preparation:true};
  s.current.track.id = 'asset';
  const prepares = [], gains = [];
  const endpoint = new BrowserEndpoint(audio, async (url, _method, body) => {
    if (url.endsWith('/track-level')) return {multiplier:.4};
    if (url.endsWith('/ticket')) return ticket(s);
    if (url.endsWith('/prepare-next')) {
      prepares.push(body);
      return {next:null, track_level_accepted:true};
    }
    return {session:s, lease_seconds:15};
  }, 'browser', () => {}, async () => {}, () => {}, () => {}, () => false, gain => gains.push(gain));
  t.after(() => { endpoint.dispose(); globalThis.localStorage = previousStorage; });
  endpoint.acceptClaim(claim(s), performance.now());
  await turn();
  await endpoint.prepareNext();
  assert.equal(prepares.length, 0);
  audio.currentTime = 75;
  await endpoint.prepareNext();
  await endpoint.prepareNext();
  assert.equal(prepares.length, 1);
  assert.equal(prepares[0].track_level_only, true);
  assert.equal(audio.paused, false);
  assert.equal(audio.src, '/audio-1');
  assert.deepEqual(gains, [.4]);
});

test('playback status shows the current reason without displaying stale error details', () => {
  assert.equal(playbackStatus({observed_state:'loading', reported_error:'track_level_pending'}), '곡 음량 확인 중');
  assert.equal(playbackStatus({observed_state:'loading', reported_error:null}), '음악 불러오는 중');
  assert.equal(playbackStatus({observed_state:'error', reported_error:'track_level_failed'}), '곡 음량을 확인하지 못했습니다');
  assert.equal(playbackStatus({observed_state:'playing', reported_error:'track_level_failed'}), '재생 중');
});

test('a late media ticket cannot restart an output after takeover', async t => {
  const pending = deferred(), audio = new Audio();
  const endpoint = new BrowserEndpoint(audio, () => pending.promise, 'browser', () => {}, async () => {}, () => {}, () => {});
  t.after(() => endpoint.dispose());
  endpoint.acceptClaim(claim(state()), performance.now());
  endpoint.update({ ...state(2), output: { id: 'other', generation: 2, connected: true } });
  pending.resolve(ticket(state()));
  await turn();
  assert.equal(audio.src, ''); assert.equal(audio.paused, true); assert.equal(endpoint.owns(), false);
});

for(const action of ['pause','stop','next','previous'])test(`${action} silences locally before a delayed Core response and stale polls cannot resume`,async t=>{
  const audio=new Audio(),s=state();
  const endpoint=new BrowserEndpoint(audio,async url=>url.endsWith('/ticket')?ticket(s):{session:s,lease_seconds:15},
    'browser',()=>{},async()=>{},()=>{},()=>{});
  t.after(()=>endpoint.dispose());endpoint.acceptClaim(claim(s),performance.now());await turn();
  assert.equal(audio.paused,false);
  endpoint.beginCommand('command',action);
  assert.equal(audio.paused,true); // No await, request or timer tick before this assertion.
  endpoint.update({...s,server_time:100});await turn();assert.equal(audio.paused,true);
  endpoint.finishCommand('older-command');await turn();assert.equal(audio.paused,true);
  const accepted={...s,version:2,transport_revision:2,desired_state:'paused'};
  endpoint.update(accepted);endpoint.finishCommand('command');await turn();assert.equal(audio.paused,true);
});

test('a command received during ticket loading invalidates the old async play callback',async t=>{
  const audio=new Audio(),pending=deferred(),s=state();
  const endpoint=new BrowserEndpoint(audio,async url=>url.endsWith('/ticket')?pending.promise:{session:s,lease_seconds:15},
    'browser',()=>{},async()=>{},()=>{},()=>{});
  t.after(()=>endpoint.dispose());endpoint.acceptClaim(claim(s),performance.now());
  endpoint.beginCommand('pause','pause');pending.resolve(ticket(s));await turn();
  assert.equal(audio.paused,true);assert.equal(audio.src,'');
  endpoint.update({...s,version:2,transport_revision:2,desired_state:'paused'});endpoint.finishCommand('pause');await turn();
  assert.equal(audio.paused,true);
});

test('failed command reconciles current Core state; an unavailable Core cannot immediately resume audio',async t=>{
  const audio=new Audio(),s=state();
  const endpoint=new BrowserEndpoint(audio,async url=>url.endsWith('/ticket')?ticket(s):{session:s,lease_seconds:15},
    'browser',()=>{},async()=>{},()=>{},()=>{});
  t.after(()=>endpoint.dispose());endpoint.acceptClaim(claim(s),performance.now());await turn();
  endpoint.beginCommand('pause','pause');endpoint.finishCommand('pause',false);await turn();
  assert.equal(audio.paused,true);
  endpoint.update({...s,server_time:100});await turn();assert.equal(audio.paused,false);
  endpoint.beginCommand('next','next');endpoint.update({...s,output:{id:'another',generation:2,connected:true}});
  endpoint.finishCommand('next');await turn();assert.equal(audio.paused,true);assert.equal(endpoint.owns(),false);
});

test('an old report rejection cannot revoke a newly claimed output', async t => {
  const pending = deferred(), audio = new Audio(); let reportCount = 0;
  const endpoint = new BrowserEndpoint(audio, async (url, method, body) => {
    if (url.endsWith('/ticket')) return ticket(state(body.generation));
    reportCount++;
    if (reportCount === 1) return pending.promise;
    return { session: state(2), lease_seconds: 15 };
  }, 'browser', () => {}, async () => {}, () => {}, () => {});
  t.after(() => endpoint.dispose());
  endpoint.acceptClaim(claim(state()), performance.now()); await turn();
  assert.equal(reportCount, 1);
  endpoint.acceptClaim(claim(state(2)), performance.now()); await turn();
  pending.reject(Object.assign(new Error('revoked old request'), { status: 403 })); await turn();
  assert.equal(endpoint.owns(), true); assert.equal(audio.paused, false); assert.equal(audio.src, '/audio-2');
});

test('autoplay denial is reported as blocked, and a direct gesture reports actual playing', async t => {
  const audio = new Audio(); audio.denied = true; const reports = [];
  const endpoint = new BrowserEndpoint(audio, async (url, method, body) => {
    if (url.endsWith('/ticket')) return ticket(state());
    reports.push(body); return { session: state(), lease_seconds: 15 };
  }, 'browser', () => {}, async () => {}, () => {}, () => {});
  t.after(() => endpoint.dispose());
  endpoint.acceptClaim(claim(state()), performance.now()); await turn();
  assert.equal(reports.at(-1).state, 'blocked'); assert.equal(reports.at(-1).error, 'autoplay');
  audio.denied = false; await endpoint.allowAudio();
  assert.equal(reports.at(-1).state, 'playing'); assert.equal(audio.currentTime, 5);
});

test('a lost Core connection expires the local output even with an in-flight report', async t => {
  const audio = new Audio(), pending = deferred(); let expired = false;
  const endpoint = new BrowserEndpoint(audio, async url => url.endsWith('/ticket') ? ticket(state()) : pending.promise,
    'browser', () => {}, async () => {}, () => { expired = true; }, () => {});
  t.after(() => endpoint.dispose());
  endpoint.acceptClaim(claim(state(), 0.05), performance.now()); await turn();
  assert.equal(audio.paused, false);
  await new Promise(resolve => setTimeout(resolve, 600));
  assert.equal(audio.paused, true); assert.equal(audio.src, ''); assert.equal(expired, true);
  pending.resolve({ session: state(), lease_seconds: 15 }); await turn();
  assert.equal(endpoint.owns(), false);
});

test('out-of-order responses cannot replace newer queue or observed state', () => {
  const current = state(3);
  assert.equal(mergeState(current, state(2)), current);
  assert.equal(mergeState(current, { ...current, server_time: 2, queue: null }), current);
  assert.deepEqual(mergeState(current, { ...current, server_time: 4, queue: null }).queue, current.queue);
});

test('natural end keeps reporting stopped and applies a delayed Core continuation', async t => {
  const audio = new Audio(), reports = []; let current = state(), tickets = 0;
  const endpoint = new BrowserEndpoint(audio, async (url, method, body) => {
    if (url.endsWith('/ticket')) { tickets++; return ticket(current); }
    reports.push(body);
    if (body.state === 'ended') current = { ...current, version: 2, transport_revision: 2, seek_revision: 2, desired_state: 'stopped', desired_position: 0 };
    return { session: current, lease_seconds: 15 };
  }, 'browser', value => endpoint.update(value), async () => {}, () => {}, () => {});
  t.after(() => endpoint.dispose());
  endpoint.acceptClaim(claim(current), performance.now()); await turn();
  audio.ended = true; audio.paused = true; audio.currentTime = 120;
  audio.dispatchEvent(new Event('ended')); await turn(); await turn();
  assert.equal(audio.paused, true); assert.equal(endpoint.owns(), true);
  assert.equal(reports.filter(r => r.state === 'ended').length, 1);
  assert.equal(reports.at(-1).state, 'stopped'); assert.equal(tickets, 1);
  current = { ...current, version: 3, transport_revision: 3, seek_revision: 3, playback_id: 'next-play', desired_state: 'playing' };
  audio.ended = false; endpoint.update(current); await turn();
  assert.equal(audio.paused, false); assert.equal(tickets, 2);
  assert.equal(reports.at(-1).state, 'playing'); assert.equal(audio.currentTime, 0);
});


test('queue versions retain the full queue across transport commands and recover mismatched snapshots', () => {
  const original={...state(),queue_version:3};
  const paused={...original,version:2,server_time:2,queue:null,desired_state:'paused'};
  const merged=mergeState(original,paused);
  assert.equal(merged.queue,original.queue);
  assert.equal(queueHint(merged),'known_queue_version=3');
  const gap=mergeState(merged,{...paused,version:3,queue_version:4,server_time:3});
  assert.equal(gap.queue,null);
  assert.equal(queueHint(gap),'');
  const replacement={...gap,server_time:4,queue:[{id:'other'}]};
  assert.equal(mergeState(gap,replacement).queue,replacement.queue);
  assert.equal(mergeState(replacement,paused),replacement);
  assert.equal(queueHint({...original,queue_version:undefined}),'');
});

test('track level retries a temporary failure before playing at the measured size', async t=>{
  t.mock.timers.enable({apis:['setTimeout','setInterval']});
  const previousStorage=globalThis.localStorage;
  globalThis.localStorage={getItem:key=>key==='music-core.track-level-matching'?'true':null};
  const audio=new Audio(), s={...state(),track_level_reporting:true}, gains=[], reports=[];
  let attempts=0, tickets=0;
  const endpoint=new BrowserEndpoint(audio,async (url,_method,body)=>{
    if(url.endsWith('/track-level')){
      if(++attempts===1)throw Object.assign(new Error('busy'),{status:503});
      return {multiplier:.4};
    }
    if(url.endsWith('/ticket')){tickets++;return ticket(s);}
    reports.push(body);
    return {session:s,lease_seconds:15};
  },'browser',()=>{},async()=>{},()=>{},()=>{},()=>false,n=>gains.push(n));
  t.after(()=>{endpoint.dispose();globalThis.localStorage=previousStorage;});
  endpoint.acceptClaim(claim(s),performance.now());
  await turn();
  assert.equal(reports.at(-1).error,'track_level_pending');
  assert.equal(tickets,0);
  t.mock.timers.tick(1000);await turn();
  assert.equal(attempts,2);
  assert.equal(tickets,1);
  assert.deepEqual(gains,[.4]);
  assert.equal(audio.paused,false);
});
