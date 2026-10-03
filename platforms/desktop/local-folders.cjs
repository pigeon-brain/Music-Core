const path=require('node:path'),crypto=require('node:crypto');
const fail=(message,status=400)=>Object.assign(Error(message),{status});
function relativeFolder(value){
 const folder=String(value??'');
 if(folder.length>2000||folder.includes('\0')||folder.includes('\\')||folder.startsWith('/')||/^[a-z]:/i.test(folder)||folder.split('/').some(s=>s==='.'||s==='..'||(!s&&folder)))throw fail('폴더 경로를 확인하세요.');
 return folder;
}
function integer(value,fallback,max){
 if(value===undefined||value===null||value==='')return fallback;
 const n=Number(value);if(!Number.isSafeInteger(n)||n<0||n>max)throw fail('표시 범위를 확인하세요.');return n;
}
/** Read one indexed directory. Never walk the filesystem or hydrate descendant tags. */
async function folderPage(adapter,item,params={}){
 if(String(params.library_id||item.id)!==String(item.id))throw fail('음악 폴더를 찾을 수 없습니다.',404);
 const folder=relativeFolder(params.path),root=await adapter.root(item);
 const directory=path.join(root,...(folder?folder.split('/'):[]));
 const rel=path.relative(root,directory);
 if(rel==='..'||rel.startsWith('..'+path.sep)||path.isAbsolute(rel))throw fail('등록된 음악 폴더 밖의 경로입니다.');
 const prefix=directory.endsWith(path.sep)?directory:directory+path.sep;
 // The next separator codepoint makes a Unicode-safe prefix range for SQLite's index.
 const upper=prefix.slice(0,-1)+String.fromCharCode(prefix.charCodeAt(prefix.length-1)+1);
 const base='scope=? AND path>=? AND path<?';
 const args=[item.id,prefix,upper],start=Array.from(prefix).length+1;
 const tail='substr(path,?)',split=`instr(${tail},?)`;
 const offset=integer(params.offset,0,1000000),limit=integer(params.limit,100,500);
 const folderOffset=integer(params.folder_offset,0,1000000),folderLimit=integer(params.folder_limit,100,500);
 const rows=adapter.db.prepare(`SELECT COUNT(*) n FROM songs WHERE ${base}`).get(...args).n;
 if(folder&&!rows)throw fail('색인에서 폴더를 찾을 수 없습니다.',404);
 const folderSql=`SELECT substr(${tail},1,${split}-1) name FROM songs WHERE ${base} AND ${split}>0 GROUP BY name`;
 const folderArgs=[start,start,path.sep,...args,start,path.sep];
 const folderTotal=adapter.db.prepare(`SELECT COUNT(*) n FROM (${folderSql})`).get(...folderArgs).n;
 const dirs=folderLimit?adapter.db.prepare(`${folderSql} ORDER BY name COLLATE NOCASE,name LIMIT ? OFFSET ?`).all(...folderArgs,folderLimit,folderOffset):[];
 const direct=`${base} AND ${split}=0`,directArgs=[...args,start,path.sep];
 const total=adapter.db.prepare(`SELECT COUNT(*) n FROM songs WHERE ${direct}`).get(...directArgs).n;
 const songs=limit?adapter.db.prepare(`SELECT body FROM songs WHERE ${direct} ORDER BY CAST(json_extract(body,'$.discNumber') AS INTEGER),CAST(json_extract(body,'$.track') AS INTEGER),title,id LIMIT ? OFFSET ?`).all(...directArgs,limit,offset).map(r=>JSON.parse(r.body)):[];
 return {library_id:item.id,path:folder,name:folder?folder.split('/').at(-1):item.name||path.basename(root),
  parent_path:folder?folder.split('/').slice(0,-1).join('/'):null,
  folders:dirs.map(({name})=>{const child=folder?folder+'/'+name:name;return {id:crypto.createHash('sha256').update(item.id+'\0'+child).digest('hex'),name,library_id:item.id,path:child,has_children:true};}),
  items:songs,total,folder_total:folderTotal,offset,limit,folder_offset:folderOffset,folder_limit:folderLimit};
}
module.exports={folderPage,relativeFolder};
