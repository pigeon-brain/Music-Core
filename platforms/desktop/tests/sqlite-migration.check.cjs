// Real migration/legacy gate + Go child against an explicitly owned fixture DB.
const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
const {spawnSync}=require('node:child_process');const {LocalCore}=require('../local-core.cjs');
async function main(){
 const profile=path.resolve(process.env.MUSIC_GO_SQLITE_TEST_PROFILE),dsn=process.env.MUSIC_GO_REMOTE_MEDIA_TEST_DSN;
 const target=new URL(dsn);assert.ok(target.pathname.startsWith('/musiccore_go_probe_'));assert.ok(['','localhost','127.0.0.1'].includes(target.hostname));
 const binary=process.env.MUSIC_GO_DESKTOP_TEST_BINARY,controllerDirectory=process.env.MUSIC_GO_DESKTOP_TEST_CONTROLLER;
 const source=path.join(profile,'local-core/library.db'),key=path.join(profile,'local-core/core.key');
 const keyBefore=fs.readFileSync(key),sourceBefore=crypto.createHash('sha256').update(fs.readFileSync(source)).digest('hex');
 const token=keyBefore.toString().trim(),manifest=JSON.parse(fs.readFileSync(path.join(profile,'snapshot/manifest.json')));
 const env={...process.env,MUSIC_DATABASE_URL:dsn,MUSIC_CORE_TOKEN:token};
 const local=new LocalCore(profile,{runtime:'go',executable:binary,databaseURL:dsn,controllerDirectory,ffmpeg:process.env.MUSIC_GO_TRANSCODE_TEST_FFMPEG||'ffmpeg'});
 let address;
 try{
  await assert.rejects(local.start(),/SQLite/);assert.equal(local.child,null);
  const init=spawnSync(binary,['--initialize-database'],{env,encoding:'utf8',timeout:30000});assert.equal(init.status,0);
  const imported=spawnSync(binary,['--import-desktop-snapshot',path.join(profile,'snapshot/transfer.ndjson'),'--desktop-snapshot-sha256',manifest.snapshot_sha256],{env,encoding:'utf8',timeout:30000});assert.equal(imported.status,0);
  const receipt=JSON.parse(imported.stdout);assert.equal(receipt.table_count,41);assert.equal(receipt.verified,true);
  fs.writeFileSync(path.join(profile,'local-core/postgres-import.json'),JSON.stringify(receipt),{flag:'wx',mode:0o600});
  console.log('PASS real SQLite snapshot import, empty PostgreSQL and verified legacy admission receipt');
  address=await local.start();
  async function request(route,body){const response=await fetch(address+route,{method:body?'POST':'GET',headers:{Authorization:'Bearer '+token,...(body?{'Content-Type':'application/json'}:{})},...(body?{body:JSON.stringify(body)}:{}),signal:AbortSignal.timeout(10000)});assert.equal(response.status,200);return response.json();}
  const preference=await request('/api/assets/asset/preferences');assert.equal(preference.favorite,true);assert.equal(preference.rating,4.5);
 const catalog=await request('/api/catalog/query',{library_ids:['lib']});assert.equal(catalog.total,1);assert.equal(catalog.items[0].metadata.title,'눈 🎵');
  const ticket=await request('/api/assets/asset/playback-ticket',{});
  const response=await fetch(address+ticket.url,{signal:AbortSignal.timeout(10000)});assert.equal(response.status,200);
  assert.deepEqual(Buffer.from(await response.arrayBuffer()),fs.readFileSync(path.join(profile,'music/합성.wav')));
  console.log('PASS migrated Go child, preserved catalog/favorite/rating and exact original playback');
  const child=local.child;await local.stop();assert.equal(child.exitCode,0);
  address=await local.start();assert.equal(local.token,token);assert.equal((await request('/api/assets/asset/preferences')).favorite,true);
  await local.stop();
  assert.deepEqual(fs.readFileSync(key),keyBefore);assert.equal(crypto.createHash('sha256').update(fs.readFileSync(source)).digest('hex'),sourceBefore);
  console.log('PASS migrated restart preserves original SQLite bytes, key and imported user preference');
  // A legacy writer can make new WAL data without changing the base DB bytes.
  fs.writeFileSync(source+'-wal',Buffer.from('synthetic pending legacy WAL'));
  await assert.rejects(local.start(),/SQLite/);fs.unlinkSync(source+'-wal');
  const before=fs.readFileSync(source);fs.appendFileSync(source,Buffer.from('synthetic legacy modification'));
  await assert.rejects(local.start(),/SQLite/);fs.writeFileSync(source,before);
  console.log('PASS changed legacy WAL/base database refuses Go without overwriting either store');
 }finally{await local.stop();}
}
main().catch(()=>{console.error('FAIL synthetic SQLite migration integration');process.exitCode=1;});
