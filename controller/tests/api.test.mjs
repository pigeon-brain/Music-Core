import test from "node:test";
import assert from "node:assert/strict";
import { createCoreApi, CoreApiError } from "../src/api/client.ts";

test("common client keeps nested rules, duplicates and expected version intact", async () => {
  const rule = { kind: "not", children: [{ kind: "condition", field: "genre", op: "missing" }] };
  const body = { name: "共通 목록", rule, entries: ["a", "a", "b"], expected_version: 7 };
  const api = createCoreApi({ transport: async (url, init) => {
    assert.equal(url, "/api/playlists/p");
    assert.equal(init.method, "PUT");
    assert.deepEqual(JSON.parse(init.body), body);
    assert.equal(init.headers["X-Music-Core-Request"], "controller");
    assert.equal(init.headers.Authorization, undefined);
    assert.equal(init.redirect, "error");
    return Response.json({ id: "p", version: 8 });
  }});
  assert.equal((await api("/playlists/p", "PUT", body)).version, 8);
});

test("shared authentication reads the current token and preserves conflict details", async () => {
  let token = "initial";
  const api = createCoreApi({ baseUrl: "https://core.example/", token: () => token, transport: async (url, init) => {
    assert.equal(url, "https://core.example/api/playlists/p");
    assert.equal(init.headers.Authorization, "Bearer updated");
    return Response.json({ detail: "다른 기기에서 변경했습니다." }, { status: 409 });
  }});
  token = "updated";
  await assert.rejects(api("/playlists/p"), error => error instanceof CoreApiError && error.status === 409 && error.message.includes("다른 기기"));
  await assert.rejects(api("//external.example/path"), /API 경로/);
});

test('caller cancellation aborts transport and rejects before an uncooperative late response', async () => {
  let resolve, forwarded;
  const api=createCoreApi({transport:(_,init)=>{forwarded=init.signal;return new Promise(r=>{resolve=r;});}});
  const abort=new AbortController();
  const pending=api('/catalog/query','POST',{query:'old'},{signal:abort.signal});
  abort.abort();
  await assert.rejects(pending,{name:'AbortError'});
  assert.equal(forwarded.aborted,true);
  resolve(Response.json({items:['stale']}));
  await new Promise(r=>setImmediate(r));
});

test('already cancelled requests never enter transport; abort after success has no side effect', async () => {
  let calls=0,forwarded;
  const api=createCoreApi({transport:async(_,init)=>{calls++;forwarded=init.signal;return Response.json({ok:true});}});
  const abort=new AbortController();abort.abort();
  await assert.rejects(api('/status','GET',undefined,{signal:abort.signal}),{name:'AbortError'});
  assert.equal(calls,0);
  const next=new AbortController();
  assert.deepEqual(await api('/status','GET',undefined,{signal:next.signal}),{ok:true});
  next.abort();assert.equal(forwarded.aborted,false);
});

test('deadline includes a stalled response body and is distinct from caller cancellation', async () => {
  let forwarded;
  const api=createCoreApi({timeoutMs:10,transport:async(_,init)=>{
    forwarded=init.signal;return {ok:true,json:()=>new Promise(()=>{})};
  }});
  await assert.rejects(api('/status'),error=>error.name!=='AbortError'&&error.message.includes('응답 시간이 초과'));
  assert.equal(forwarded.aborted,true);
});

test('Core Controller opts into display metadata only for playback snapshots and keeps queue version hints',async()=>{
  const requests=[];
  const transport=async path=>{requests.push(path);return Response.json({});};
  const api=createCoreApi({displayQueueMetadata:true,transport});
  await api('/playback/current','PUT');
  await api('/playback/sessions','POST',{name:'session'});
  await api('/playback/sessions/id?known_queue_version=7');
  await api('/playback/sessions/id/commands','POST',{action:'pause'});
  await api('/playback/sessions/id/output/report?known_version=3','POST',{});
  await api('/playback/sessions');
  await api('/playback/sessions/id/output/ticket','POST',{});
  await createCoreApi({transport})('/playback/sessions/id');
  assert.deepEqual(requests,[
    '/api/playback/current?queue_metadata=display',
    '/api/playback/sessions?queue_metadata=display',
    '/api/playback/sessions/id?known_queue_version=7&queue_metadata=display',
    '/api/playback/sessions/id/commands?queue_metadata=display',
    '/api/playback/sessions/id/output/report?known_version=3&queue_metadata=display',
    '/api/playback/sessions',
    '/api/playback/sessions/id/output/ticket',
    '/api/playback/sessions/id',
  ]);
});
