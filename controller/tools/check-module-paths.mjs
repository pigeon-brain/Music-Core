import {readdir} from 'node:fs/promises';
import {resolve,relative} from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';

// TypeScript resolves extensionless imports across .ts/.tsx/.js variants.
// These names must remain unambiguous on case-insensitive Windows filesystems.
export function modulePathCollisions(paths){
 const modules=new Map(),directories=new Map(),collisions=[];
 function add(map,key,path){const previous=map.get(key);if(previous!==undefined&&previous!==path)collisions.push([previous,path]);else map.set(key,path);}
 for(const path of paths){
  const parts=path.split('/');
  for(let i=1;i<parts.length;i++){const dir=parts.slice(0,i).join('/');add(directories,dir.toLowerCase(),dir);}
  if(/\.d\.(?:ts|mts|cts)$/i.test(path))continue;
  if(/\.(?:[cm]?[jt]s|[jt]sx)$/i.test(path))add(modules,path.replace(/\.[^.]+$/,'').toLowerCase(),path);
 }
 return [...new Map(collisions.map(pair=>[pair.join('\0'),pair])).values()];
}
export async function checkModulePaths(root){
 const paths=[];
 async function walk(directory){for(const item of await readdir(directory,{withFileTypes:true})){
  const full=resolve(directory,item.name);
  if(item.isSymbolicLink())throw Error('Module source must not contain symlinks: '+relative(root,full));
  if(item.isDirectory())await walk(full);else if(item.isFile())paths.push(relative(root,full).replaceAll('\\','/'));
 }}
 await walk(root);
 const conflicts=modulePathCollisions(paths);
 if(conflicts.length)throw Error('Case-insensitive module path collision:\n'+conflicts.map(pair=>'  '+pair.join(' / ')).join('\n'));
 return paths.length;
}
if(process.argv[1]&&import.meta.url===pathToFileURL(resolve(process.argv[1])).href){
 try{const count=await checkModulePaths(fileURLToPath(new URL('../src',import.meta.url)));console.log(`Module paths checked: ${count} files`);}
 catch(error){console.error(error.message);process.exitCode=1;}
}
