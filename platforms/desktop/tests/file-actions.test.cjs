const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),path=require('node:path');
const {FileActions,relativeParts,within}=require('../file-actions.cjs');
test('remote folder mapping is verified, persists across reopen, and rejects escaping paths',async t=>{
 const parent=path.resolve(__dirname,'../../../.local');const directory=await fs.mkdtemp(path.join(parent,'file-actions-test-'));
 t.after(async()=>{assert.equal(path.dirname(directory),parent);await fs.rm(directory,{recursive:true,force:true});});
 const root=path.join(directory,'music');await fs.mkdir(root);await fs.writeFile(path.join(root,'track.flac'),'fixture');let prompts=0,opened=[];
 const services={dialog:{showOpenDialog:async()=>{prompts++;return {canceled:false,filePaths:[root]};}},shell:{showItemInFolder:file=>opened.push(file)}};
 const body={library_id:'library',library_name:'example',relative_path:'track.flac',root:'untrusted-server-root'};
 const unmapped=await new FileActions(directory,services,null).reveal('https://core.example',body);
 assert.equal(unmapped.mapping_required,true);assert.equal(prompts,0);assert.equal(opened.length,0);
 await new FileActions(directory,services,null).reveal('https://core.example',body,false,true);
 await new FileActions(directory,services,null).reveal('https://core.example',body);
 assert.equal(prompts,1);assert.equal(opened.length,1);assert.equal(opened[0],path.join(root,'track.flac'));
 await assert.rejects(new FileActions(directory,services,null).reveal('https://core.example',{...body,relative_path:'missing.flac'}));
 assert.equal(opened.length,1);
 for(const bad of ['../secret','/absolute','C:/secret','track.flac:stream','a/../../b'])assert.throws(()=>relativeParts(bad));
 await assert.rejects(within(root,'missing.flac'));
 await assert.rejects(new FileActions(directory,services,null).image('copy',{content_base64:'!!',mime:'image/png'}));
});
