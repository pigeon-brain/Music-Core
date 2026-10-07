const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),os=require('node:os'),path=require('node:path');
const {LocalCore}=require('../local-core.cjs');
test('Go desktop refuses an unconfigured PostgreSQL and preserves the legacy SQLite/token',async t=>{
 const directory=fs.mkdtempSync(path.join(os.tmpdir(),'musiccore-local-preservation-'));
 t.after(()=>fs.rmSync(directory,{recursive:true,force:true}));
 const local=new LocalCore(directory,{runtime:'go',executable:process.execPath});
 await assert.rejects(local.start(),/PostgreSQL/);
 assert.equal(fs.existsSync(local.directory),false);
 fs.mkdirSync(local.directory);const database=Buffer.from('synthetic legacy DB marker');
 fs.writeFileSync(path.join(local.directory,'library.db'),database);fs.writeFileSync(path.join(local.directory,'core.key'),'synthetic-existing-desktop-token');
 local.databaseURL='postgresql://unused.invalid/musiccore_go_probe_test';
 await assert.rejects(local.start(),/SQLite/);
 assert.deepEqual(fs.readFileSync(path.join(local.directory,'library.db')),database);
 assert.equal(fs.readFileSync(path.join(local.directory,'core.key'),'utf8'),'synthetic-existing-desktop-token');
 assert.equal(local.child,null);
});
