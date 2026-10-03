import {Plus, Trash2} from 'lucide-react';
import {connectionRequest} from './connectionBridge';
export type AdvancedConnection = {
  legacy?:boolean; headers:{name:string;value:string}[];
  basic:{enabled:boolean;sameCredentials:boolean;username:string;password:string};
  certificate?:{ref?:string;alias?:string;name:string;password?:string};
};
export const emptyAdvanced = ():AdvancedConnection => ({headers:[],basic:{enabled:false,sameCredentials:true,username:'',password:''}});
export default function ConnectionAdvanced({value,onChange,subsonic,passwordAuth,busy,work}: {
  value:AdvancedConnection;onChange:(value:AdvancedConnection)=>void;subsonic:boolean;passwordAuth:boolean;busy:boolean;work:(callback:()=>Promise<unknown>)=>Promise<void>;
}) {
  const basic=(patch:Partial<AdvancedConnection['basic']>)=>onChange({...value,basic:{...value.basic,...patch}});
  return <details className="connection-advanced"><summary>고급 연결 설정</summary><div className="connection-advanced-body">
    {subsonic&&passwordAuth&&<label className="connection-remember"><input type="checkbox" checked={!!value.legacy} onChange={e=>onChange({...value,legacy:e.target.checked})}/>레거시 인증 사용<small>구형 Subsonic · 일부 Ampache/Nextcloud 서버</small></label>}
    <label className="connection-remember"><input type="checkbox" checked={value.basic.enabled} onChange={e=>basic({enabled:e.target.checked,sameCredentials:subsonic&&passwordAuth})}/>HTTP 기본 인증 헤더 전송</label>
    {value.basic.enabled&&<div className="connection-advanced-fields">
      {subsonic&&passwordAuth&&<label className="connection-remember"><input type="checkbox" checked={value.basic.sameCredentials} onChange={e=>basic({sameCredentials:e.target.checked})}/>음악 서버의 사용자 이름·비밀번호 사용</label>}
      {(!subsonic||!passwordAuth||!value.basic.sameCredentials)&&<><label>프록시 사용자 이름<input value={value.basic.username} onChange={e=>basic({username:e.target.value})} autoComplete="off"/></label><label>프록시 비밀번호<input type="password" value={value.basic.password} onChange={e=>basic({password:e.target.value})} autoComplete="new-password" placeholder="수정 시 비워 두면 저장된 비밀번호 유지"/></label></>}
    </div>}
    <div className="connection-header-title"><strong>사용자 정의 헤더</strong><button type="button" disabled={busy||value.headers.length>=20} onClick={()=>onChange({...value,headers:[...value.headers,{name:'',value:''}]})}><Plus size={16}/>추가</button></div>
    {value.headers.map((row,i)=><div className="connection-header-row" key={i}><input aria-label={`헤더 ${i+1} 이름`} placeholder="X-Auth-Token" value={row.name} onChange={e=>onChange({...value,headers:value.headers.map((r,n)=>n===i?{...r,name:e.target.value}:r)})} autoCapitalize="off" spellCheck={false}/><input aria-label={`헤더 ${i+1} 값`} type="password" placeholder="값" value={row.value} onChange={e=>onChange({...value,headers:value.headers.map((r,n)=>n===i?{...r,value:e.target.value}:r)})} autoComplete="new-password"/><button type="button" className="icon-button" aria-label={`헤더 ${i+1} 삭제`} onClick={()=>onChange({...value,headers:value.headers.filter((_,n)=>n!==i)})}><Trash2 size={16}/></button></div>)}
    <div className="connection-header-title"><strong>클라이언트 인증서</strong><button type="button" disabled={busy} onClick={()=>void work(async()=>{const chosen=await connectionRequest<AdvancedConnection['certificate']&{cancelled?:boolean}>('certificate-select');if(chosen&&!chosen.cancelled)onChange({...value,certificate:chosen});})}>인증서 선택</button></div>
    {value.certificate&&<><div className="connection-certificate"><span>{value.certificate.name}</span><button type="button" onClick={()=>onChange({...value,certificate:undefined})}>제거</button></div>{value.certificate.ref&&<label>인증서 파일 암호<input type="password" value={value.certificate.password||''} onChange={e=>onChange({...value,certificate:{...value.certificate!,password:e.target.value}})} autoComplete="new-password"/></label>}</>}
    <p className="settings-note">PC: .p12/.pfx 파일 · Android: 기기에 설치된 인증서. 고급 설정은 이 서버의 목록·커버·재생·다운로드 요청에 적용합니다.</p>
  </div></details>;
}
