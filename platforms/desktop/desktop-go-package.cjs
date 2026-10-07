// Build-time verification/copy of an owned standalone Go package. No user state.
const fs=require('node:fs'),path=require('node:path'),crypto=require('node:crypto');
function hash(file){const fd=fs.openSync(file,'r'),digest=crypto.createHash('sha256'),buffer=Buffer.alloc(256*1024);try{let n;while((n=fs.readSync(fd,buffer,0,buffer.length,null))>0)digest.update(buffer.subarray(0,n));return digest.digest('hex');}finally{fs.closeSync(fd);}}
function files(directory){const result=[];function walk(dir){for(const entry of fs.readdirSync(dir,{withFileTypes:true})){const file=path.join(dir,entry.name),info=fs.lstatSync(file);if(info.isSymbolicLink())throw Error('Go package contains a link');if(info.isDirectory())walk(file);else if(info.isFile())result.push(path.relative(directory,file).split(path.sep).join('/'));else throw Error('Go package contains a special file');}}walk(directory);return result.sort();}
function verify(directory,platform){
 directory=fs.realpathSync(directory);if(!['win32','linux'].includes(platform))throw Error('Unsupported Go desktop target');
 const manifest=JSON.parse(fs.readFileSync(path.join(directory,'MANIFEST.json'),'utf8'));if(!Array.isArray(manifest)||manifest.length>200000)throw Error('Invalid Go package manifest');
 const known=new Set();
 for(const row of manifest){
  if(typeof row.path!=='string'||!row.path||row.path.includes('\\')||row.path.split('/').some(p=>!p||p==='.'||p==='..')||path.isAbsolute(row.path)||known.has(row.path)||!Number.isSafeInteger(row.bytes)||row.bytes<0||!/^[0-9a-f]{64}$/.test(row.sha256))throw Error('Invalid Go package entry');
  known.add(row.path);
 }
 const actual=files(directory).filter(name=>name!=='MANIFEST.json');if(actual.length!==known.size||actual.some(name=>!known.has(name)))throw Error('Unexpected Go package file');
 for(const row of manifest){const file=path.join(directory,...row.path.split('/'));if(fs.statSync(file).size!==row.bytes||hash(file)!==row.sha256)throw Error('Go package checksum mismatch');}
 const binary=platform==='win32'?'music-core-go.exe':'music-core-go',build=JSON.parse(fs.readFileSync(path.join(directory,'BUILD.json'),'utf8'));
 if(build.target!==(platform==='win32'?'windows':'linux')+'/amd64'||!/^[0-9a-f]{40}$/.test(build.source_tree))throw Error('Go package target mismatch');
 for(const required of ['bin/'+binary,'LICENSE','THIRD_PARTY.md','tools/export_desktop_sqlite.py','tools/bootstrap_c81925a30f62.sql','tools/README.ko.md'])if(!known.has(required))throw Error('Incomplete Go desktop package');
 const fd=fs.openSync(path.join(directory,'bin',binary),'r'),header=Buffer.alloc(64);
 try{if(fs.readSync(fd,header,0,64,0)!==64)throw Error('Invalid Go executable');if(platform==='win32'){const pe=Buffer.alloc(6),offset=header.readUInt32LE(60);if(header.subarray(0,2).toString()!=='MZ'||offset>fs.fstatSync(fd).size-6||fs.readSync(fd,pe,0,6,offset)!==6||pe.toString('hex')!=='504500006486')throw Error('Expected Windows amd64 PE');}else if(header.subarray(0,4).toString('hex')!=='7f454c46'||header.readUInt16LE(18)!==62)throw Error('Expected Linux amd64 ELF');}finally{fs.closeSync(fd);}
 const selected=actual.filter(name=>name==='bin/'+binary||['BUILD.json','LICENSE','THIRD_PARTY.md'].includes(name)||name.startsWith('tools/')||name.startsWith('licenses/'));
 if(!selected.some(name=>name.startsWith('licenses/go/'))||!selected.some(name=>name.startsWith('licenses/metadata/')))throw Error('Go dependency notices missing');
 return {directory,binary,build,selected};
}
function copy(checked,appDirectory){
 const target=path.join(appDirectory,'native/core/MusicCoreGo');fs.mkdirSync(target,{recursive:true});
 for(const name of checked.selected){const relative=name==='bin/'+checked.binary?checked.binary:name,file=path.join(target,...relative.split('/'));fs.mkdirSync(path.dirname(file),{recursive:true});fs.copyFileSync(path.join(checked.directory,...name.split('/')),file,fs.constants.COPYFILE_EXCL);}
 if(process.platform!=='win32')fs.chmodSync(path.join(target,checked.binary),0o755);
 const manifest=files(target).map(name=>({path:name,bytes:fs.statSync(path.join(target,name)).size,sha256:hash(path.join(target,name))}));
 fs.writeFileSync(path.join(target,'MANIFEST.json'),JSON.stringify(manifest,null,2)+'\n',{flag:'wx'});
 fs.writeFileSync(path.join(appDirectory,'core-runtime.json'),JSON.stringify({runtime:'go',source_tree:checked.build.source_tree})+'\n',{flag:'wx'});
 return {files:manifest.length,source_tree:checked.build.source_tree};
}
module.exports={verify,copy,files,hash};
