import type {Library} from './types';

const labels:Record<string,string>={disabled:'자동 스캔 꺼짐',ready:'자동 스캔 대기',waiting:'자동 스캔 대기',paused:'자동 스캔 일시 정지',active:'스캔 진행 중'};
const reasons:Record<string,string>={
  authentication:'인증 정보를 확인해야 합니다.',
  permission:'음악을 읽을 권한을 확인해야 합니다.',
  invalid_format:'파일 태그나 음악 서버의 응답 형식을 확인해야 합니다.',
  failure_limit:'연속 실패 횟수에 도달해 반복 실행을 멈췄습니다.',
  storage_recovery:'음악 저장소 연결을 확인하는 중입니다. 연결이 돌아오면 전체 스캔을 다시 실행합니다.',
  startup_cooldown:'최근 실패한 작업을 바로 반복하지 않고 기다립니다.',
};
export default function AutoScanStatus({value}:{value:Library['auto_scan']}){
  if(!value)return null;
  const known=Object.hasOwn(labels,value.status);
  const title=known?labels[value.status]:'자동 스캔 상태를 확인할 수 없습니다';
  const reason=value.reason&&Object.hasOwn(reasons,value.reason)?reasons[value.reason]:null;
  const count=Number.isSafeInteger(value.consecutive_failures)&&value.consecutive_failures>0?value.consecutive_failures:null;
  const next=value.status==='waiting'&&value.next_at?new Date(value.next_at):null;
  return <div className="storage-scan-report auto-scan-status" role="status">
    <strong>{title}</strong>
    {count!==null&&value.status!=='disabled'&&<p className="small">{value.reason==='storage_recovery'&&count>=value.failure_limit?`연속 연결 확인 실패 ${count}회 이상`:`연속 실패 ${count}회`}</p>}
    {reason&&known&&<p className="settings-note">{reason}</p>}
    {next&&Number.isFinite(next.getTime())&&<p className="small">다음 확인 예정: {next.toLocaleString()}</p>}
    {value.status==='paused'&&<p className="settings-note">원인을 해결한 뒤 ‘다시 스캔’으로 전체 스캔을 시작하세요. 수동 스캔은 계속 사용할 수 있습니다.</p>}
  </div>;
}
