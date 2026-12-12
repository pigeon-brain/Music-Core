export function formatMiB(bytes:number){
  return `${(bytes/1024**2).toLocaleString(undefined,{maximumFractionDigits:1})} MiB`;
}

export function formatStorageSize(bytes:number){
  if(bytes<1024)return `${bytes.toLocaleString()} B`;
  if(bytes<1024**2)return `${(bytes/1024).toLocaleString(undefined,{maximumFractionDigits:1})} KiB`;
  return formatMiB(bytes);
}
