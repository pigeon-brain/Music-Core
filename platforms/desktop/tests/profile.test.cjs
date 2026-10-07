const {test}=require('node:test'),assert=require('node:assert/strict');
const fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {configureProfile}=require('../profile.cjs'),{Connections}=require('../connections.cjs');
const saved={items:[{id:'saved',kind:'core',name:'Saved server',url:'https://music.example'}],activeId:'saved'};
test('packaged name change retains connection and local Core; explicit QA profile stays isolated',t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-profile-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const old=path.join(dir,'Music Core');fs.mkdirSync(path.join(old,'local-core'),{recursive:true});fs.writeFileSync(path.join(old,'connections.json'),JSON.stringify(saved));fs.writeFileSync(path.join(old,'local-core','marker'),'existing DB');
 const paths={appData:dir,userData:old};const app={isPackaged:true,commandLine:{hasSwitch:()=>false},getPath:key=>paths[key],setPath:(key,value)=>paths[key]=value};
 const profile=configureProfile(app);assert.equal(profile,path.join(dir,'music-core-desktop'));assert.equal(new Connections(profile,{}).data.activeId,'saved');assert.equal(fs.readFileSync(path.join(profile,'local-core','marker'),'utf8'),'existing DB');
 app.commandLine.hasSwitch=()=>true;paths.userData=path.join(dir,'qa');assert.equal(configureProfile(app),paths.userData);
 app.commandLine.getSwitchValue=()=>path.join(dir,'explicit-qa');assert.equal(configureProfile(app),path.join(dir,'explicit-qa'));
 app.commandLine.getSwitchValue=()=> 'relative';assert.throws(()=>configureProfile(app),/절대 경로/);
});
test('incomplete or empty primary restores nonempty backup; unreadable settings fail without deletion',t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-profile-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const file=path.join(dir,'connections.json');fs.writeFileSync(file+'.backup',JSON.stringify(saved));
 for(const primary of ['{',JSON.stringify({items:[],activeId:null})]){fs.writeFileSync(file,primary);assert.equal(new Connections(dir,{}).data.activeId,'saved');}
 fs.writeFileSync(file+'.backup','{');fs.writeFileSync(file,'{');assert.throws(()=>new Connections(dir,{}));assert.equal(fs.readFileSync(file,'utf8'),'{');
});
test('empty canonical profile does not block migration of an existing legacy connection',t=>{
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'music-profile-'));t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const canonical=path.join(dir,'music-core-desktop'),old=path.join(dir,'Music Core');fs.mkdirSync(canonical);fs.mkdirSync(old);
 fs.writeFileSync(path.join(canonical,'connections.json'),JSON.stringify({items:[],activeId:null}));fs.writeFileSync(path.join(old,'connections.json.backup'),JSON.stringify(saved));
 const paths={appData:dir,userData:old},app={isPackaged:true,commandLine:{hasSwitch:()=>false},getPath:key=>paths[key],setPath:(key,value)=>paths[key]=value};
 assert.equal(configureProfile(app),canonical);assert.equal(new Connections(canonical,{}).data.activeId,'saved');
});
