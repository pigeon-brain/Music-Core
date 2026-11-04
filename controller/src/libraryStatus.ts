import type {Library,ScanJob} from './types';

const states:Record<string,string>={queued:'스캔 대기',running:'스캔 중',complete:'스캔 완료',partial:'일부 파일 확인 필요',failed:'스캔 실패',interrupted:'스캔 중단',not_scanned:'스캔 전',unavailable:'음악 폴더 연결 끊김'};
export function libraryStatus(library:Library,job?:ScanJob):string {
  // A completed old job must not hide an unavailable mount.
  if(library.status==='unavailable')return states.unavailable;
  const state=job?.status||library.status;
  return states[state]||state;
}
export const rootAdvice:Record<string,{title:string;advice:string}>={
  accessible:{title:'음악 폴더 접근 정상',advice:'파일을 복원하거나 이동했다면 다시 스캔해 목록에 반영하세요.'},
  unreachable:{title:'음악 폴더에 접근할 수 없습니다',advice:'NAS 공유 이름과 서버 마운트를 확인하세요. 빈 로컬 폴더를 음악 원본으로 등록하지 마세요.'},
  permission_denied:{title:'음악 폴더 읽기 권한이 없습니다',advice:'서버 서비스 계정과 NAS 읽기 계정의 기존 권한을 확인하세요.'},
  identity_changed:{title:'음악 폴더의 연결 정보가 바뀌었습니다',advice:'볼륨 교체·마운트 변경 후 원래 음악 폴더인지 확인이 필요합니다. 기존 라이브러리를 삭제하거나 다시 등록하지 마세요.'},
  remote:{title:'외부 음악 서버 저장소',advice:'외부 서버 연결 상태는 저장소의 연결 검사에서 확인하세요.'},
};
