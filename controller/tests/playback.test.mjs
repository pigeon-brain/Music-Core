import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import ts from 'typescript';

async function sourceModule(path) {
  let text = await readFile(new URL(path, import.meta.url), 'utf8');
  if(text.includes("from './streamQuality'")) {
    const quality=await readFile(new URL('../src/playback/streamQuality.ts',import.meta.url),'utf8');
    const compiled=ts.transpileModule(quality,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
    text=text.replace("from './streamQuality'",`from 'data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}'`);
  }
  if(text.includes("from './types'")) {
    const types=await readFile(new URL('../src/playback/types.ts',import.meta.url),'utf8');
    const compiled=ts.transpileModule(types,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}}).outputText;
    text=text.replace("from './types'",`from 'data:text/javascript;base64,${Buffer.from(compiled).toString('base64')}'`);
  }
  const { outputText } = ts.transpileModule(text, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } });
  return import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`);
}
const { BrowserEndpoint } = await sourceModule('../src/playback/BrowserEndpoint.ts');
const { mergeState, queueHint } = await sourceModule('../src/playback/types.ts');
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
