import {useState} from 'react';

export type StreamCache = {max_bytes:number;used_bytes:number;account_bytes:number;prefetch:boolean;scope:string;error:string|null};
const mib=(n:number)=>(n/1024/1024).toLocaleString(undefined,{maximumFractionDigits:1});
export default function StreamCacheSettings({value,busy,save,clear}:{value:StreamCache;busy:boolean;save:(max:number,prefetch:boolean)=>void;clear:()=>void}) {
  const [limit,setLimit]=useState(String(value.max_bytes/1024/1024)),[prefetch,setPrefetch]=useState(value.prefetch);
  const amount=Number(limit),valid=limit.trim()!==''&&Number.isInteger(amount)&&(amount===0||(amount>=16&&amount<=2048));
  return <section className="panel offline-settings" aria-label="재생 임시 캐시">
    <h2>재생 임시 캐시</h2>
    <p>앱 전체 {mib(value.used_bytes)} / {mib(value.max_bytes)} MiB · 현재 계정 {mib(value.account_bytes)} MiB</p>
    <div className="row"><label>임시 캐시 한도 (MiB)<input type="number" min="0" max="2048" step="1" value={limit} onChange={e=>setLimit(e.target.value)}/></label>
      <label className="row"><input type="checkbox" checked={prefetch} onChange={e=>setPrefetch(e.target.checked)}/>다음 곡 미리 받기</label>
      <button disabled={busy||!valid} onClick={()=>save(amount*1024*1024,prefetch)}>캐시 설정 저장</button>
      <button disabled={busy||!value.account_bytes} onClick={clear}>현재 계정 임시 캐시 비우기</button></div>
    <small>0은 끔, 사용 범위는 16~2048MiB입니다. 오프라인 보관 용량과 별도이며 오래 사용하지 않은 데이터부터 지웁니다. 재생 중에는 캐시가 다시 채워집니다.</small>
    <small>무제한 네트워크에서 곡의 마지막 60초에 다음 곡을 준비합니다. 일시정지·큐 변경·출력 전환 시 준비를 취소합니다. 임시 캐시 재생에도 Core 연결이 필요합니다.</small>
    {value.error&&<p className="error" role="alert">{value.error}</p>}
  </section>;
}
