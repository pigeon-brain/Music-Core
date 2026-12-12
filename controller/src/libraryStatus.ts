import type {Library,ScanJob} from './types';

const states:Record<string,string>={queued:'스캔 대기',running:'스캔 중',complete:'스캔 완료',partial:'일부 파일 확인 필요',failed:'스캔 실패',interrupted:'스캔 중단',not_scanned:'스캔 전',unavailable:'음악 폴더 연결 끊김'};
export function scanStatusLabel(status:string):string {
  return states[status]||status;
}
export function isActiveScan(job?:ScanJob):boolean {
  return job?.status==='queued'||job?.status==='running';
}
export function libraryStatus(library:Library,job?:ScanJob):string {
  if(job&&isActiveScan(job))return scanStatusLabel(job.status);
  // The library badge describes the full scan after a folder job finishes.
  return scanStatusLabel(library.status==='unavailable'||job?.progress?.folder_path?library.status:job?.status||library.status);
}
export const rootAdvice:Record<string,{title:string;advice:string}>={
  accessible:{title:'음악 폴더 접근 정상',advice:'파일을 복원하거나 이동했다면 다시 스캔해 목록에 반영하세요.'},
  unreachable:{title:'음악 폴더에 접근할 수 없습니다',advice:'NAS 공유 이름과 서버 마운트를 확인하세요. 빈 로컬 폴더를 음악 원본으로 등록하지 마세요.'},
  permission_denied:{title:'음악 폴더 읽기 권한이 없습니다',advice:'서버 서비스 계정과 NAS 읽기 계정의 기존 권한을 확인하세요.'},
  check_timeout:{title:'음악 폴더의 응답을 기다리고 있습니다',advice:'시간 안에 연결 상태를 확인하지 못했습니다. 저장소 연결이 돌아오면 상태를 다시 확인하세요. 기존 스캔 기록은 유지됩니다.'},
  check_busy:{title:'다른 저장소의 연결을 확인하고 있습니다',advice:'응답을 기다리는 저장소가 있어 새 확인을 시작하지 못했습니다. 잠시 후 상태를 다시 확인하세요.'},
  identity_changed:{title:'음악 폴더의 연결 정보가 바뀌었습니다',advice:'원래 폴더를 다시 연결하세요. 볼륨을 교체했다면 다시 스캔으로 상태를 확인한 뒤 교체 폴더 검증을 진행하세요.'},
  remote:{title:'외부 음악 서버 저장소',advice:'외부 서버 연결 상태는 저장소의 연결 검사에서 확인하세요.'},
};

export function scanProgressLabel(progress:ScanJob['progress']):string {
  const stages:Record<string,string>={reading:'파일 확인',indexing:'목록 반영'};
  const parts:string[]=[];
  if(progress.stage&&stages[progress.stage])parts.push(stages[progress.stage]);
  const count=(value:unknown):value is number=>typeof value==='number'&&Number.isFinite(value)&&value>=0;
  if(count(progress.files_seen))parts.push(`확인한 파일 ${progress.files_seen.toLocaleString()}개`);
  if(count(progress.files_read))parts.push(`읽은 파일 ${progress.files_read.toLocaleString()}개`);
  if(count(progress.unchanged))parts.push(`변경 없음 ${progress.unchanged.toLocaleString()}개`);
  if(count(progress.bytes_read))parts.push(`${(progress.bytes_read/1024**3).toFixed(1)} GiB`);
  if(count(progress.error_count)&&progress.error_count>0)parts.push(`오류 ${progress.error_count.toLocaleString()}개`);
  return parts.join(' · ');
}
