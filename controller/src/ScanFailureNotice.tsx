import {AlertTriangle} from 'lucide-react';
const messages:Record<string,{title:string;advice:string}>={
 authentication:{title:'음악 서버 인증이 거부됐습니다',advice:'연결 설정의 계정과 인증 정보를 확인한 뒤 다시 스캔하세요.'},
 permission:{title:'음악을 읽을 권한이 없습니다',advice:'음악 폴더나 외부 서버의 읽기 권한을 확인하세요.'},
 timeout:{title:'음악 서버의 응답 시간이 초과됐습니다',advice:'서버와 네트워크 상태를 확인한 뒤 다시 스캔하세요.'},
 connection:{title:'음악 서버에 연결하지 못했습니다',advice:'서버가 실행 중인지, 현재 네트워크에서 접근할 수 있는지 확인하세요.'},
 invalid_format:{title:'음악 정보의 형식을 읽지 못했습니다',advice:'파일 태그나 외부 서버 응답을 확인해야 합니다. 같은 요청을 반복해도 해결되지 않을 수 있습니다.'},
 storage_unavailable:{title:'음악 폴더에 접근할 수 없습니다',advice:'원래 음악 폴더를 다시 연결하세요. 연결 끊김을 파일 삭제로 판단하지 않습니다.'},
 source_changed:{title:'스캔 중 음악 저장소의 연결 정보가 바뀌었습니다',advice:'현재 연결된 음악 폴더를 확인하세요. 교체한 폴더라면 검증 후 연결해야 합니다.'},
 interrupted:{title:'스캔이 완료되기 전에 중단됐습니다',advice:'서버 상태를 확인하고 필요한 범위의 스캔을 다시 시작하세요.'},
 internal:{title:'스캔을 완료하지 못했습니다',advice:'스캔 보고서와 서버 상태를 확인하세요. 원인이 확인되지 않은 오류입니다.'},
};
export default function ScanFailureNotice({code}:{code:string}){
 const value=Object.prototype.hasOwnProperty.call(messages,code)?messages[code]:messages.internal;
 return <div className="scan-failure-notice" role="alert"><AlertTriangle size={19} aria-hidden="true"/><div><strong>{value.title}</strong><p>{value.advice}</p></div></div>;
}
