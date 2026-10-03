const fs=require('node:fs'),path=require('node:path');
const validate=require('./connection-validator.cjs');
const {writeFileSync}=require('atomically');
function checked(data){if(!validate(data))throw unreadable();return data;}
function readFile(file){return checked(JSON.parse(fs.readFileSync(file,'utf8').replace(/^\uFEFF/,'')));}
function unreadable(error){
 const failure=Error('저장된 연결 설정을 읽을 수 없습니다. 새 저장소를 등록하지 말고 설정 파일의 접근 권한이나 백업을 확인하세요.');
 failure.code=error?.code||'INVALID_CONNECTION_SETTINGS';return failure;
}
class ConnectionStore {
 constructor(directory){
  this.file=path.join(directory,'connections.json');this.backup=this.file+'.backup';
  this.source='primary';this.knownSaved=false;
  // Only ENOENT means no file. existsSync also hides access errors, which must
  // never turn an existing installation into first-run onboarding.
  let primaryMissing=false;
  try{fs.readFileSync(this.file);}catch(error){if(error.code==='ENOENT')primaryMissing=true;else throw unreadable(error);}
  if(primaryMissing){const backup=this.readBackup();if(backup?.items.length)this.restore(backup);else this.source='new';}
  if(primaryMissing&&this.source==='new'){fs.mkdirSync(directory,{recursive:true});writeFileSync(this.file,JSON.stringify({items:[],activeId:null}),{mode:0o600});}
  try{readFile(this.file);}
  catch(error){const backup=this.readBackup();if(!backup?.items.length)throw unreadable(error);this.restore(backup);}
  const data=this.read();this.knownSaved=data.items.length>0;
 }
 readBackup(){
  try{fs.readFileSync(this.backup);}catch(error){if(error.code==='ENOENT')return null;throw unreadable(error);}
  try{return readFile(this.backup);}
  catch(error){throw unreadable(error);}
 }
 restore(data){
  // Keep a damaged/empty primary for recovery, outside distributed app files.
  try{fs.copyFileSync(this.file,this.file+'.previous');}catch(error){if(error.code!=='ENOENT')throw unreadable(error);}
  writeFileSync(this.file,JSON.stringify(data),{mode:0o600});this.source='backup';
 }
 read(){
  let current,error;
  try{current=readFile(this.file);}catch(failure){error=failure;}
  if(current?.items?.length){this.knownSaved=true;return current;}
  let backup;
  backup=this.readBackup();
  if(backup?.items.length){this.restore(backup);this.knownSaved=true;return backup;}
  if(error||!current?.items||this.knownSaved)throw unreadable(error?.code==='ENOENT'?undefined:error);
  return current;
 }
 write(data){
  // The precompiled validator preserves the schema without a runtime compiler.
  // Both replacements retry transient Windows locks and keep complete snapshots.
  checked(data);writeFileSync(this.file,JSON.stringify(data),{mode:0o600});
  writeFileSync(this.backup,JSON.stringify(data),{mode:0o600});
  this.knownSaved=data.items.length>0;
 }
}
module.exports={ConnectionStore};
