const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {Connections}=require('../connections.cjs');
const saved={items:[{id:'existing',kind:'core',name:'Existing server',url:'https://music.example'}],activeId:'existing'};
function profile(t){const directory=fs.mkdtempSync(path.join(os.tmpdir(),'music-store-'));t.after(()=>fs.rmSync(directory,{recursive:true,force:true}));return {directory,file:path.join(directory,'connections.json')};}
test('an already open first-run screen reads a subsequently recovered durable profile',t=>{
 const {directory,file}=profile(t),c=new Connections(directory,{});
 assert.equal(c.list(false).items.length,0);
 fs.writeFileSync(file,JSON.stringify(saved));
 assert.equal(c.list(false).activeId,'existing');assert.equal(c.get('existing').url,'https://music.example');
 const before=fs.readFileSync(file,'utf8');c.select('existing');assert.equal(fs.readFileSync(file,'utf8'),before);
});
test('read permission failures are not mistaken for missing configuration or overwritten',t=>{
 const {directory,file}=profile(t);fs.writeFileSync(file,JSON.stringify(saved));
 const read=fs.readFileSync;
 const mock=t.mock.method(fs,'readFileSync',function(filename,...args){if(filename===file){const error=Error('Access denied');error.code='EACCES';throw error;}return read.call(this,filename,...args);});
 assert.throws(()=>new Connections(directory,{}),{code:'EACCES'});mock.mock.restore();
 assert.deepEqual(JSON.parse(fs.readFileSync(file,'utf8')),saved);
});
test('missing primary restores its complete backup and later file loss never becomes first run',t=>{
 const {directory,file}=profile(t);fs.writeFileSync(file+'.backup',JSON.stringify(saved));
 const c=new Connections(directory,{});assert.equal(c.data.activeId,'existing');assert.equal(c.settings.source,'backup');
 assert.deepEqual(JSON.parse(fs.readFileSync(file,'utf8')),saved);
 fs.unlinkSync(file);fs.unlinkSync(file+'.backup');assert.throws(()=>c.list(false),{code:'INVALID_CONNECTION_SETTINGS'});
});
test('malformed item schema preserves the original bytes instead of showing an empty list',t=>{
 const {directory,file}=profile(t),raw=JSON.stringify({items:[{id:'existing',secret:'private-placeholder'}],activeId:'existing'});fs.writeFileSync(file,raw);
 assert.throws(()=>new Connections(directory,{}),error=>!error.message.includes('private-placeholder'));
 assert.equal(fs.readFileSync(file,'utf8'),raw);
});
test('an empty primary and damaged backup are not accepted as a new installation',t=>{
 const {directory,file}=profile(t);fs.writeFileSync(file,JSON.stringify({items:[],activeId:null}));fs.writeFileSync(file+'.backup','{');
 assert.throws(()=>new Connections(directory,{}),{code:'INVALID_CONNECTION_SETTINGS'});assert.equal(fs.readFileSync(file+'.backup','utf8'),'{');
});

test('compiled validation preserves advanced credentials and rejects invalid writes atomically',t=>{
 const {directory,file}=profile(t),value=structuredClone(saved);
 Object.assign(value.items[0],{secret:'encrypted-token',transportSecret:'encrypted-certificate',auth:'apiKey',username:'사용자',futureOption:{enabled:true}});
 fs.writeFileSync(file,'\uFEFF'+JSON.stringify(value));
 const c=new Connections(directory,{});assert.deepEqual(c.data,value);
 c.settings.write(value);const bytes=fs.readFileSync(file,'utf8');
 for(const patch of [{kind:'invalid'},{name:'x'.repeat(101)},{secret:123},{url:null},{id:''}]){
  const bad=structuredClone(value);Object.assign(bad.items[0],patch);
  assert.throws(()=>c.settings.write(bad));assert.equal(fs.readFileSync(file,'utf8'),bytes);
 }
 assert.deepEqual(JSON.parse(fs.readFileSync(file+'.backup','utf8')),value);
 fs.writeFileSync(file,'{');const restored=new Connections(directory,{});
 assert.deepEqual(restored.data,value);assert.equal(restored.settings.source,'backup');
});
