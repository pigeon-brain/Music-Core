export type SelectionStorage={selected_count:number;known_bytes:string;unknown_count:number};
export function validSelectionStorage(value:unknown):value is SelectionStorage{
 if(!value||typeof value!=='object')return false;
 const row=value as SelectionStorage;
 return Number.isInteger(row.selected_count)&&row.selected_count>=0&&row.selected_count<=5000&&
  Number.isInteger(row.unknown_count)&&row.unknown_count>=0&&row.unknown_count<=row.selected_count&&
  typeof row.known_bytes==='string'&&/^(0|[1-9][0-9]{0,39})$/.test(row.known_bytes)&&
  (row.selected_count!==0||row.known_bytes==='0');
}
export function estimateSize(bytes:string){
 const number=Number(bytes),units=['B','KiB','MiB','GiB','TiB','PiB'];let unit=0,value=number;
 while(value>=1024&&unit<units.length-1){value/=1024;unit++;}
 return `${value.toLocaleString(undefined,{maximumFractionDigits:1})} ${units[unit]}`;
}
export default function SmartStoragePreview({value,loading}:{value:SelectionStorage|null;loading:boolean}){
 return <p className="small muted" role="status">{loading?'저장 용량을 확인하는 중…':value
  ?<>선택한 {value.selected_count.toLocaleString()}곡 · {value.unknown_count?'크기가 확인된 원본':'원본 합계'} 약 {estimateSize(value.known_bytes)}{value.unknown_count>0&&` · ${value.unknown_count.toLocaleString()}곡 크기 미확인`}<br/>다른 목록과 공유하는 파일에 따라 기기에 추가로 필요한 공간은 달라집니다.</>
  :'저장 용량을 확인할 수 없습니다.'}</p>;
}
