const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {install}=require('../player-protocol.cjs');
test('native file requests remain bound to the active library/account and carry precise range headers',async t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-native-file-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const file=path.join(dir,'song.flac');fs.writeFileSync(file,'0123456789');
 let native,handle,reads=0,current={item:{id:'library-A',kind:'files'},files:{file:async(item,id)=>{reads++;if(id!=='song')throw Error('Unavailable');return file;}}};
 install({registerFileProtocol:(_s,h)=>native=h,handle:(_s,h)=>handle=h},{},dir,()=>current);
 const redirected=await handle(new Request('music-core://player/subsonic-stream?id=song'));
 const url=redirected.headers.get('location');assert.equal(redirected.status,307);assert.equal(new URL(url).searchParams.get('scope'),'library-A');
 const request=(target=url,headers={},method='GET')=>new Promise(resolve=>native({url:target,headers,method},resolve));
 const reply=await request(url,{Range:'bytes=2-5'});assert.equal(reply.path,file);assert.equal(reply.statusCode,206);assert.equal(reply.headers['content-range'],'bytes 2-5/10');assert.equal(reply.headers['content-length'],'4');
 assert.equal((await request(url,{Range:'bytes=100-'})).error,-328);
 for(const bad of [url.replace('scope=library-A','scope=library-B'),url.replace('//player/','//evil/'),url.replace('/stream?','/other?')])assert.equal((await request(bad)).error,-6);
 const before=reads;assert.equal((await request(url,{},'POST')).error,-6);assert.equal(reads,before);
 current={...current,item:{id:'library-B',kind:'files'}};assert.equal((await request()).error,-6);
 current={item:{id:'remote',kind:'subsonic'},media:{file:(scope,id)=>{assert.equal(scope,'remote');assert.equal(id,'song');return file;}}};
 const offline='music-core-file://player/stream?id=song&scope=remote&offline=1';assert.equal((await request(offline)).path,file);
 assert.equal((await request(offline.replace('&offline=1',''))).error,-6);
 current={...current,item:{id:'remote',kind:'jellyfin'}};
 assert.equal((await request(offline)).path,file);
 const sourceOffline=await handle(new Request('music-core://player/subsonic-stream?id=song&offline=1'));assert.equal(sourceOffline.status,307);
 const noScope=sourceOffline.headers.get('location').replace('scope=remote','scope=other');assert.equal((await request(noScope)).error,-6);
});
test('source-media original artwork bypasses cache and strips validators while normal media and HEAD retain semantics',async()=>{
 let handle;const calls=[],current={item:{id:'jf',kind:'jellyfin',url:'https://music.example/jf',transport:{headers:[{name:'Cache-Control',value:'max-age=1000'}]}},secret:'test-native-token'};
 install({registerFileProtocol:()=>{},handle:(_s,h)=>handle=h},{fetch:async(url,init)=>{calls.push(init);return new Response(init.method==='HEAD'?null:'image',{status:init.headers.has('Range')?206:200,headers:{'Cache-Control':'public, max-age=86400',ETag:'"upstream"','Last-Modified':'Tue, 01 Sep 2026 12:00:00 GMT','Content-Type':'image/jpeg',...(init.headers.has('Range')?{'Content-Range':'bytes 0-4/5'}:{})}});}},__dirname,()=>current);
 const spec=encodeURIComponent(JSON.stringify({path:'/Items/song/Images/Primary'})),url='music-core://player/source-media?spec='+spec;
 const original=await handle(new Request(url+'&size=0'));assert.equal(await original.text(),'image');assert.equal(original.headers.get('Cache-Control'),'no-store');assert.equal(original.headers.get('ETag'),null);assert.equal(original.headers.get('Last-Modified'),null);assert.equal(calls[0].headers.get('Cache-Control'),'no-store');assert.equal(calls[0].headers.get('Pragma'),'no-cache');assert.equal(calls[0].cache,'no-store');
 const normal=await handle(new Request(url+'&size=384',{headers:{Range:'bytes=0-4'}}));assert.equal(normal.status,206);assert.equal(normal.headers.get('ETag'),'"upstream"');assert.equal(normal.headers.get('Cache-Control'),'public, max-age=86400');assert.equal(normal.headers.get('Content-Range'),'bytes 0-4/5');assert.equal(calls[1].headers.get('Range'),'bytes=0-4');assert.equal(calls[1].headers.get('Pragma'),null);assert.equal(calls[1].cache,undefined);
 const head=await handle(new Request(url+'&size=0',{method:'HEAD'}));assert.equal(head.body,null);assert.equal(calls[2].method,'HEAD');assert.equal(head.headers.get('Cache-Control'),'no-store');assert.equal(head.headers.get('ETag'),null);
});
test('source-media applies native source authentication and range while rejecting malformed descriptors',async()=>{
 let handle,calls=0;const current={item:{id:'jf',kind:'jellyfin',url:'https://music.example/jellyfin'},secret:'private-native-token'};
 install({registerFileProtocol:()=>{},handle:(_s,h)=>handle=h},{fetch:async(url,init)=>{calls++;assert.equal(new URL(url).pathname,'/jellyfin/Audio/song/stream');assert.equal(init.headers.get('X-Emby-Token'),'private-native-token');assert.equal(init.headers.get('Range'),'bytes=2-4');assert.equal(init.headers.get('Authorization'),null);return new Response('234',{status:206});}},__dirname,()=>current);
 const spec=encodeURIComponent(JSON.stringify({path:'/Audio/song/stream',query:{static:true}}));assert.equal((await handle(new Request('music-core://player/source-media?spec='+spec,{headers:{Range:'bytes=2-4',Authorization:'renderer-override'}}))).status,206);
 for(const value of ['broken',encodeURIComponent(JSON.stringify({path:'https://outside.example'})),encodeURIComponent(JSON.stringify({path:'/Audio/song',headers:{Authorization:'renderer-override'}}))])assert.equal((await handle(new Request('music-core://player/source-media?spec='+value))).status,502);
 assert.equal(calls,1);
});
