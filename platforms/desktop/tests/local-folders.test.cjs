const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs/promises'),os=require('node:os'),path=require('node:path');
const {LocalFiles}=require('../local-files.cjs');
test('indexed folder pages isolate roots, preserve Unicode and hydrate only direct requested songs',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-folders-')),music=path.join(root,'음악 🎵');await fs.mkdir(music);
 const adapter=new LocalFiles(root),item={id:'scope',url:music,name:'나의 음악'};
 t.after(async()=>{adapter.close();assert.equal(path.dirname(root),os.tmpdir());await fs.rm(root,{recursive:true,force:true});});
 const put=adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
 function row(scope,id,relative,body){put.run(scope,id,path.join(music,...relative.split('/')),0,0,'seen','album','artist',id,body??JSON.stringify({id,title:id,path:relative,discNumber:1,track:1}));}
 row('scope','root','root.flac');row('scope','a','100%_🎵/a.flac');row('scope','b','100%_🎵/sub/b.flac','bad JSON: descendant must not hydrate');row('scope','c','100%_other/c.flac');row('other','hidden','secret/d.flac');
 let page=(await adapter.request(item,'getFolderPage',{library_id:'scope',limit:1,folder_limit:1})).data.folderPage;
 assert.equal(page.name,'나의 음악');assert.equal(page.total,1);assert.equal(page.folder_total,2);assert.equal(page.folders.length,1);assert.equal(page.items[0].id,'root');
 page=(await adapter.request(item,'getFolderPage',{path:'100%_🎵',limit:1})).data.folderPage;
 assert.equal(page.total,1);assert.equal(page.folder_total,1);assert.equal(page.folders[0].path,'100%_🎵/sub');assert.equal(page.items[0].id,'a');assert.equal(page.parent_path,'');
 const tree=(await adapter.request(item,'getFolderPage',{path:'100%_🎵/sub',limit:0})).data.folderPage;assert.equal(tree.total,1);assert.deepEqual(tree.items,[]);
 for(const folder of ['../secret','/secret','C:/secret','a\\b','a//b','a/./b','a/../b'])await assert.rejects(adapter.request(item,'getFolderPage',{path:folder}),e=>e.status===400);
 await assert.rejects(adapter.request(item,'getFolderPage',{library_id:'other'}),e=>e.status===404);
 await assert.rejects(adapter.request(item,'getFolderPage',{path:'missing'}),e=>e.status===404);
 await assert.rejects(adapter.request(item,'getFolderPage',{limit:501}),e=>e.status===400);
 assert.equal((await adapter.request(item,'getMusicFolders')).data.musicFolders.musicFolder[0].id,'scope');
 const explain=adapter.db.prepare('EXPLAIN QUERY PLAN SELECT path FROM songs WHERE scope=? AND path>=? AND path<?').all('scope',music+path.sep,music+path.sep+'z');
 assert.ok(explain.some(r=>r.detail.includes('by_path')),JSON.stringify(explain));
});

test('scoped local revisions reject missing, same-size replacement and out-of-root originals',async t=>{
 const root=await fs.mkdtemp(path.join(os.tmpdir(),'music-folder-retry-')),music=path.join(root,'music');
 await fs.mkdir(music);
 const adapter=new LocalFiles(root),item={id:'scope',url:music},file=path.join(music,'song.flac');
 t.after(async()=>{adapter.close();await fs.rm(root,{recursive:true,force:true});});
 await fs.writeFile(file,'four');
 const initial=await fs.stat(file);
 const put=adapter.db.prepare('INSERT INTO songs VALUES(?,?,?,?,?,?,?,?,?,?)');
 put.run(item.id,'song',file,initial.mtimeMs,4,'seen','album','artist','song','{}');
 const verify=()=>adapter.request(item,'verifyOfflineFiles',{ids:['song','song']});
 assert.deepEqual((await verify()).data.revisions,[{id:'song',size:4,mtime:initial.mtimeMs}]);
 await assert.rejects(adapter.request({...item,id:'another'},'verifyOfflineFiles',{ids:['song']}),/곡을 찾을/);
 await fs.writeFile(file,'new!');
 await fs.utimes(file,initial.atime,new Date(initial.mtimeMs+5000));
 await assert.rejects(verify(),/원본 파일이 변경/);
 await fs.truncate(file,1);
 await assert.rejects(verify(),/원본 파일이 변경/);
 const outside=path.join(root,'outside.flac');
 await fs.writeFile(outside,'four');
 await fs.unlink(file);
 await assert.rejects(verify(),{code:'ENOENT'});
 await fs.symlink(outside,file);
 await assert.rejects(verify(),/음악 폴더 밖/);
});
