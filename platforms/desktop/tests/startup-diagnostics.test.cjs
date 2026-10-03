const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {StartupDiagnostics,savedSetupSelection,reopenedSetupSelection}=require('../startup-diagnostics.cjs');
test('startup journal begins before settings load, survives restart, is bounded and excludes credentials',t=>{
 const directory=fs.mkdtempSync(path.join(os.tmpdir(),'music-startup-'));t.after(()=>fs.rmSync(directory,{recursive:true,force:true}));
 const file=path.join(directory,'connections.json');fs.writeFileSync(file,'existing settings');
 const first=new StartupDiagnostics(directory,{version:'test',pid:1,profile:'test',url:'https://private.example',token:'secret'});
 first.record({phase:'profile-ready'});first.record({phase:'startup-error',code:'EACCES',message:'private secret'});
 const second=new StartupDiagnostics(directory,{version:'test',pid:2,profile:'test'});second.record({phase:'loaded',connections:1});
 let result=JSON.parse(fs.readFileSync(second.file));assert.equal(result.history[1].code,'EACCES');assert.equal(result.history[1].pid,1);
 for(let i=0;i<30;i++)second.record({phase:'loaded',connections:1});
 result=JSON.parse(fs.readFileSync(second.file));assert.equal(result.history.length,20);
 assert.equal(JSON.stringify(result).includes('secret'),false);assert.equal(JSON.stringify(result).includes('private.example'),false);
 assert.equal(fs.readFileSync(file,'utf8'),'existing settings');
});
test('reopening the shortcut retries a saved setup window after network retry exhaustion',()=>{
 const setup='file:///app/connect.html', data={items:[{id:'saved'}],activeId:'saved'};
 assert.equal(reopenedSetupSelection(setup,setup,data,{state:{phase:'failed',retryScheduled:false}}),'saved');
 assert.equal(reopenedSetupSelection(setup,setup,data,{pending:Promise.resolve()}),null);
 assert.equal(reopenedSetupSelection('https://music.example/',setup,data,{state:null}),null);
 assert.equal(reopenedSetupSelection(setup,setup,{items:[],activeId:null},{state:null}),null);
});
test('stray setup navigation reuses saved selection without interfering with failed connection recovery or first install',()=>{
 const setup='file:///app/connect.html',data={items:[{id:'saved'},{id:'other'}],activeId:'saved'};
 assert.equal(savedSetupSelection(setup,setup,data,{state:null,pending:null}),'saved');
 assert.equal(savedSetupSelection('https://music.example/',setup,data,{}),null);
 assert.equal(savedSetupSelection(setup,setup,{items:[],activeId:null},{}),null);
 assert.equal(savedSetupSelection(setup,setup,data,{state:{phase:'failed'}}),null);
 assert.equal(savedSetupSelection(setup,setup,data,{pending:Promise.resolve()}),null);
});
