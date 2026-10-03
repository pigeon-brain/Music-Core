export const PLAYLIST_FILE_LIMIT = 2 * 1024 * 1024;
export type FileDocument = {content_base64:string; encoding:string; relative_library_id:string|null; playlist_folder:string; mappings:PathMapping[]};
export type PathMapping = {library_id:string; root:string};
export type FileAsset = {id:string; library_id:string; path:string; available:boolean; title:string};
export type PreviewRow = {line:number; source:string; label:string; status:string; match:string|null; candidates:string[]; candidate_count:number};
export type FilePreview = {name:string; encoding:string; revision:string; total:number; matched:number; unavailable:number; items:PreviewRow[]; assets:Record<string,FileAsset>};
export type ImportRequest = {document:FileDocument; preview_revision:string; choices:(string|null)[]; skipped_confirmed:boolean; playlist_id:string; operation_id:string; user_id:string; name:string};
export type ExportResult = {filename:string; text:string; total:number; unavailable:number; kind:string};

export function initialChoices(preview:FilePreview) {
  return preview.items.map(row => ['matched','unavailable'].includes(row.status) && row.candidates.length===1 ? row.candidates[0] : null);
}
export function importRequest(document:FileDocument, preview:FilePreview, choices:(string|null)[], name:string, userId:string, skipped:boolean):ImportRequest {
  if(!name.trim()) throw new Error('목록 이름을 입력하세요.');
  if(choices.length!==preview.items.length || !choices.some(Boolean)) throw new Error('가져올 곡을 한 곡 이상 선택하세요.');
  if(choices.some(v=>v===null) && !skipped) throw new Error('선택하지 않은 항목을 제외할지 확인하세요.');
  return structuredClone({document,preview_revision:preview.revision,choices,skipped_confirmed:skipped,
    playlist_id:crypto.randomUUID(),operation_id:crypto.randomUUID(),user_id:userId,name:name.trim()});
}
export async function readPlaylistFile(file:File):Promise<{name:string; content_base64:string}> {
  if(file.size>PLAYLIST_FILE_LIMIT) throw new Error('M3U 파일은 2MiB까지 지원합니다.');
  const bytes=new Uint8Array(await file.arrayBuffer());
  if(bytes.length>PLAYLIST_FILE_LIMIT) throw new Error('M3U 파일은 2MiB까지 지원합니다.');
  let binary='';
  for(let i=0;i<bytes.length;i+=8192) binary+=String.fromCharCode(...bytes.subarray(i,i+8192));
  return {name:file.name,content_base64:btoa(binary)};
}
