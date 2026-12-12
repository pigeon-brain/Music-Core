// Older native bridges keep the controlled message but can drop the typed
// HTTP status. Match only their download error and Electron's known IPC wrapper.
export function offlineDownloadStatus(error:unknown){
  const status=(error as {status?:unknown}|null)?.status;
  if(typeof status==='number'&&Number.isInteger(status)&&status>=100&&status<=599)return status;
  const message=error instanceof Error?error.message:'';
  return Number(/^(?:Error invoking remote method 'music-core-connections': Error: )?원본 다운로드 실패 \((\d{3})\)\.$/.exec(message)?.[1]??0);
}
