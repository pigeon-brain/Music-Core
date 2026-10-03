import 'fake-indexeddb/auto';
import test from 'node:test';
import assert from 'node:assert/strict';
import {build} from 'esbuild';
const bundle=await build({stdin:{contents:"export * from './src/api/folderBrowser';export * from './src/api/musicProvider';export * from './src/api/directApi';",resolveDir:process.cwd()},bundle:true,platform:'node',format:'esm',write:false});
const {FolderBrowser,SubsonicProvider,createDirectApi,songTrack}=await import(`data:text/javascript;base64,${Buffer.from(bundle.outputFiles[0].text).toString('base64')}`);
globalThis.window={};
const query=(params={})=>new URLSearchParams(params);

test('music folder roots use remote identities and never scan the catalog',async()=>{
  const calls=[],browser=new FolderBrowser(async(endpoint,params)=>{calls.push({endpoint,params});return {data:{musicFolders:{musicFolder:[{id:7,name:'Jazz',path:'/private/server/root'},{id:'7',name:'Duplicate'},{id:'music:two',name:'Classical'}]}},total:null};},songTrack);
  const page=await browser.browse(query({folder_offset:'1',folder_limit:'1',limit:'0'}));
  assert.deepEqual(calls.map(call=>call.endpoint),['getMusicFolders']);assert.equal(page.library_id,null);assert.equal(page.parent_path,null);assert.equal(page.total,0);assert.equal(page.folder_total,2);
  assert.deepEqual(page.folders,[{id:'music:two',name:'Classical',library_id:'music:two',path:'',has_children:true}]);
  assert.equal(JSON.stringify(page).includes('/private/server/root'),false);
});

test('indexes list only immediate folders and root songs, deduplicate before independent paging',async()=>{
  const calls=[],browser=new FolderBrowser(async(endpoint,params)=>{calls.push({endpoint,params});return {data:{indexes:{shortcut:[{id:'same',name:'Shortcut'}],index:[{artist:[{id:'same',name:'Duplicate'},{id:'artist::opaque',name:'Artist'}]}],child:[{id:'dir/slash',isDir:true,title:'Directory'},{id:'song1',title:'One',parent:'directory'},{id:'song1',title:'Duplicate'},{id:'song2',title:'Two'}]}},total:null};},songTrack);
  const page=await browser.browse(query({library_id:'musicFolder:1',offset:'1',limit:'1',folder_offset:'1',folder_limit:'2'}));
  assert.deepEqual(calls,[{endpoint:'getIndexes',params:{musicFolderId:'musicFolder:1'}}]);
  assert.equal(page.folder_total,3);assert.equal(page.total,2);assert.deepEqual(page.folders.map(folder=>folder.path),['artist::opaque','dir/slash']);assert.equal(page.items[0].id,'song2');assert.equal(page.items[0].library_id,'musicFolder:1');
});

test('opaque directory IDs and server parent survive pagination; tree loads normalize no songs',async()=>{
  const calls=[],browser=new FolderBrowser(async(endpoint,params)=>{calls.push({endpoint,params});return {data:{directory:{id:params.id,name:'Disc 1',parent:'parent/opaque::id',child:[{id:'deep::dir',isDir:true,title:'Inner'},{id:'track',title:'Track',discNumber:1,bitRate:900},{id:'track',title:'Duplicate'}]}},total:null};},songTrack);
  const page=await browser.browse(query({library_id:'lib',path:'folder/opaque::id'}));
  assert.deepEqual(calls,[{endpoint:'getMusicDirectory',params:{id:'folder/opaque::id'}}]);assert.equal(page.path,'folder/opaque::id');assert.equal(page.parent_path,'parent/opaque::id');assert.equal(page.items[0].metadata.bitrate,900000);assert.equal(page.total,1);
  const tree=new FolderBrowser(async()=>({data:{directory:{name:'Tree',child:[{id:'track',title:'Track'},{id:'folder',isDir:true}]}},total:null}),()=>{throw Error('A tree must not hydrate songs');});
  const treePage=await tree.browse(query({library_id:'lib',path:'dir',limit:'0'}));assert.deepEqual(treePage.items,[]);assert.equal(treePage.total,1);assert.equal(treePage.folders.length,1);
});

test('local folder pages normalize only the adapter page and retain its totals',async()=>{
  const calls=[],provider=new SubsonicProvider(crypto.randomUUID(),async(endpoint,params)=>{calls.push({endpoint,params});return {data:{folderPage:{library_id:params.library_id,path:params.path,name:'Jazz',parent_path:'',folders:[{id:'Jazz/Live',name:'Live',path:'Jazz/Live',has_children:false}],items:[{id:'song',title:'Song',path:'Jazz/song.flac',albumId:'album'}],total:10000,folder_total:300,offset:params.offset,limit:params.limit,folder_offset:params.folder_offset,folder_limit:params.folder_limit}},total:null};},'files');
  await provider.store.set('preferences:song',{favorite:true,rating:4});
  const page=await createDirectApi(provider)('/browse/folders?library_id=local&path=Jazz&offset=100&limit=1&folder_limit=1');
  assert.equal(page.total,10000);assert.equal(page.folder_total,300);assert.equal(page.items.length,1);assert.equal(page.items[0].metadata.favorite,true);assert.equal(page.items[0].metadata.rating,4);assert.equal(page.parent_path,'');
  assert.deepEqual(calls,[{endpoint:'getFolderPage',params:{library_id:'local',path:'Jazz',offset:100,limit:1,folder_offset:0,folder_limit:1}}]);
  await assert.rejects(()=>createDirectApi(provider)('/browse/folders','DELETE'),{status:405});
});

test('folder cache is limited to eight small pages, clones results, and belongs to its provider instance',async()=>{
  let count=0;const request=async(_endpoint,params)=>{count++;return {data:{directory:{id:params.id,name:params.id,child:[]}},total:null};};
  const browser=new FolderBrowser(request,songTrack);
  const first=await browser.browse(query({library_id:'lib',path:'0'}));first.name='Mutated';
  assert.equal((await browser.browse(query({library_id:'lib',path:'0'}))).name,'0');assert.equal(count,1);
  for(let n=1;n<=8;n++)await browser.browse(query({library_id:'lib',path:String(n)}));
  await browser.browse(query({library_id:'lib',path:'0'}));assert.equal(count,10);
  await new FolderBrowser(request,songTrack).browse(query({library_id:'lib',path:'0'}));assert.equal(count,11);
  await browser.browse(query({library_id:'lib',path:'0',refresh:'manual:1'}));assert.equal(count,12);
  await browser.browse(query({library_id:'lib',path:'0',refresh:'manual:1'}));assert.equal(count,12);
  const currentTime=Date.now;Date.now=()=>currentTime()+31000;
  try{await browser.browse(query({library_id:'lib',path:'0',refresh:'manual:1'}));assert.equal(count,13);}finally{Date.now=currentTime;}
});

test('unsupported APIs fail explicitly and invalid bounds fail before any transport calls',async()=>{
  const browser=new FolderBrowser(async()=>{throw Object.assign(Error('Not supported'),{status:400});},songTrack);
  await assert.rejects(()=>browser.browse(query()),{status:501});
  for(const params of [{path:'directory'},{limit:'-1'},{limit:'501'},{offset:'1.5'},{folder_offset:'1000001'},{folder_limit:'invalid'}])await assert.rejects(()=>browser.browse(query(params)),{status:400});
  for(const status of [401,403,404,409]){
    const denied=new FolderBrowser(async()=>{throw Object.assign(Error('Private details'),{status});},songTrack);
    await assert.rejects(()=>denied.browse(query()),{status});
  }
});

test('aborted navigation rejects promptly and late responses do not populate the cache',async()=>{
  let release,calls=0,transportSignal;const pending=new Promise(resolve=>release=resolve);
  const browser=new FolderBrowser(async(_endpoint,_params,signal)=>{calls++;transportSignal=signal;return calls===1?pending:{data:{directory:{id:'dir',name:'Current',child:[]}},total:null};},songTrack);
  const abort=new AbortController(),first=browser.browse(query({library_id:'lib',path:'dir'}),abort.signal);abort.abort();
  await assert.rejects(first,{name:'AbortError'});assert.equal(transportSignal,abort.signal);
  release({data:{directory:{id:'dir',name:'Stale',child:[]}},total:null});await new Promise(resolve=>setImmediate(resolve));
  assert.equal((await browser.browse(query({library_id:'lib',path:'dir'}))).name,'Current');assert.equal(calls,2);
  await assert.rejects(()=>browser.browse(query(),abort.signal),{name:'AbortError'});assert.equal(calls,2);
  const provider=new SubsonicProvider(crypto.randomUUID(),async()=>{throw Error('Aborted requests cannot reach transport');});
  await assert.rejects(()=>createDirectApi(provider)('/browse/folders','GET',undefined,{signal:abort.signal}),{name:'AbortError'});
});
