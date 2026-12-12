const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {FileActions,relativeParts,within}=require('../file-actions.cjs');
test('remote folder mapping is verified, persists across reopen, and rejects escaping paths',async t=>{
 const parent=await fs.realpath(os.tmpdir());const directory=await fs.mkdtemp(path.join(parent,'musiccore-file-actions-'));
 t.after(async()=>{assert.equal(path.dirname(directory),parent);await fs.rm(directory,{recursive:true,force:true});});
 const root=path.join(directory,'music');await fs.mkdir(root);await fs.writeFile(path.join(root,'track.flac'),'fixture');let prompts=0,opened=[],selection=null;
 const services={dialog:{showOpenDialog:async()=>{prompts++;return selection?{canceled:false,filePaths:[selection]}:{canceled:true};}},shell:{showItemInFolder:file=>opened.push(file)}};
 const body={library_id:'library',library_name:'example',relative_path:'track.flac',root:'untrusted-server-root'};
 const files=new FileActions(directory,services,null);
 assert.deepEqual(await files.reveal('https://core.example',body),{cancelled:true});
 assert.equal(prompts,1);assert.equal(opened.length,0);
 selection=root;
 await files.reveal('https://core.example',body);
 await new FileActions(directory,services,null).reveal('https://core.example',body);
 assert.equal(prompts,2);assert.deepEqual(opened,[path.join(root,'track.flac'),path.join(root,'track.flac')]);
 const replacement=path.join(directory,'restored');
 await fs.rename(root,replacement);
 selection=replacement;
 await files.reveal('https://core.example',body);
 await new FileActions(directory,services,null).reveal('https://core.example',body);
 assert.equal(prompts,3);assert.deepEqual(opened.slice(2),[path.join(replacement,'track.flac'),path.join(replacement,'track.flac')]);
 await assert.rejects(files.reveal('https://core.example',{...body,relative_path:'missing.flac'}));
 assert.equal(opened.length,4);
 for(const bad of ['../secret','/absolute','C:/secret','track.flac:stream','a/../../b'])assert.throws(()=>relativeParts(bad));
 await assert.rejects(within(root,'missing.flac'));
 await assert.rejects(new FileActions(directory,services,null).image('copy',{content_base64:'!!',mime:'image/png'}));
});

test('image actions reject oversized data before native bitmap allocation',async()=>{
 const bytes=Buffer.from([255,216,255,192,0,11,8,23,112,23,112,1,1,17,0]);
 const files=new FileActions('.', {nativeImage:new Proxy({}, {get(){throw Error('unexpected native decode');}})}, null);
 for(const action of ['copy','save']){
  await assert.rejects(files.image(action,{mime:'image/jpeg',content_base64:bytes.toString('base64')}),/크기가 너무 큽니다/);
 }
});

test('saving a large JPEG writes the original bytes without decoding or resizing',async t=>{
 const directory=await fs.mkdtemp(path.join(os.tmpdir(),'musiccore-original-save-'));
 t.after(()=>fs.rm(directory,{recursive:true,force:true}));
 const output=path.join(directory,'original.jpg');
 const bytes=Buffer.alloc(9*1024*1024,0x12);
 // A 6000 × 6000 JPEG header for the native-allocation guard.
 Buffer.from([255,216,255,192,0,11,8,23,112,23,112,1,1,17,0,255,218]).copy(bytes);
 bytes[bytes.length-2]=255;bytes[bytes.length-1]=217;
 const files=new FileActions(directory,{
  nativeImage:new Proxy({}, {get(){throw Error('unexpected bitmap decode');}}),
  dialog:{showSaveDialog:async()=>({canceled:false,filePath:output})},
 },null);
 const input={mime:'image/jpeg',content_base64:bytes.toString('base64')};
 assert.deepEqual(await files.image('save',input),{saved:true});
 assert.deepEqual(await fs.readFile(output),bytes);
 await assert.rejects(files.image('copy',input),/크기가 너무 큽니다/);
});

test('Windows album reveal opens the verified containing folder and reports shell failure',async()=>{
 const expected=String.raw`\\server\share\music\album`;
 const candidate=expected+'\\track.flac';
 let fail=false;
 const files=new FileActions('.', {shell:{
  async openPath(folder) {assert.equal(folder,expected);return fail?'Explorer unavailable':'';},
  showItemInFolder(){assert.fail('UNC reveal needs a checked result');},
 }}, null);
 assert.deepEqual(await files.openLocated(candidate),{opened:true,path:candidate});
 fail=true;
 await assert.rejects(files.openLocated(candidate),/Windows 탐색기/);
});
