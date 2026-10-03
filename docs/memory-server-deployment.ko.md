# 메모리 최적화 서버 배포 결과

확인일: 2026-10-04. 주소·계정·로그·DB 내용은 기록하지 않는다.

## 결과

이번 서버 배포는 **적용되지 않았다**. 기존 서비스는 원래 코드로 복구했으며 health가 정상이다. Windows 패키징·측정·GitHub 릴리스와 실제 서버 적용은 별도 상태다.

대상은 Core 지연 import 변경 8개 파일, 최종 Controller 정적 파일, `VERSION` 0.3.87이었다. 설정·음악·DB 구조 변경은 배포 범위에 포함하지 않았다.

## 확인한 순서

1. 기존 strict known_hosts SSH 연결을 사용했다. 배포 직전 health 정상, 활성 출력 lease 0개, 대기·실행 중 스캔 0개를 확인했다.
2. 배포 파일 SHA-256, 경로 허용 목록, Core 파일 문법을 검사하고 기존 Core 8개 파일과 Controller 전체의 코드 백업을 만들었다. 기존 서버에는 `VERSION` 파일이 없었다.
3. `systemctl stop music-core`의 배포 도구 대기 제한 30초가 만료됐다. 서버의 `TimeoutStopUSec`는 90초였다. 자동 rollback도 두 번째 stop 대기에서 만료돼, 코드 복사·DB 덤프·서비스 start에 도달하지 못했다.
4. 추가 배포를 중지했다. 읽기 전용 확인 당시 서비스는 failed/failed, MainPID 0, health 실패였다. 백업의 기존 일반 파일 43개를 현재 파일과 비교했으며 모두 동일했다. Core 8개 파일과 Controller index를 포함한다.
5. 승인된 원본 서비스 복구 범위에서 `systemctl start music-core`를 처음으로 한 번 실행했다. 반환 코드 0, active/running, MainPID 존재, Result success, 미완료 서비스 job 0개, health 정상을 확인했다.
6. 복구 직전 Core 8개 및 Controller 전체 SHA-256이 백업과 동일했고 index도 동일했다. 원래 없던 `VERSION`도 생성되지 않았다. kill, 설정 변경, 다른 서비스 수정, 추가 코드 배포는 수행하지 않았다.

## 읽기 전용 종료 진단

이번 종료에 해당하는 journal 20개 메시지를 원문 출력 없이 종류별로 집계했다. systemd의 `stop-sigterm` 상태 timeout 1회, stop 시작부터 timeout까지 90.20초, 실패 결과 `timeout`, SIGKILL 기록을 확인했다. 따라서 도구의 30초 대기 초과 이후에도 정상 종료가 완료되지 않았고, systemd 자체의 90초 종료 제한까지 도달했다. 운영자가 kill 명령을 실행한 것은 아니다.

Uvicorn의 연결 종료 대기 기록 1회가 있었으며 정상 application shutdown complete 기록은 없었다. background task 대기, Python traceback, CancelledError, TimeoutError 기록은 해당 구간에서 확인되지 않았다. 이 집계만으로 어떤 연결이 종료를 막았는지는 확정하지 않았다. 진단 후에도 서비스 active/running, Result success, 미완료 job 없음 상태를 확인했다.

## DB와 임시 파일

코드 교체 전에 중단됐고, 배포 도구는 DB 쓰기·migration·복원을 실행하지 않았다. DB 덤프와 배포 전후 fingerprint 단계에는 도달하지 못했으므로 **DB fingerprint 동등성 검증을 완료했다고 표현하지 않는다**. 기존 서비스 시작 과정의 정상 런타임 상태 갱신과 무관한 DB 불변 증명도 수행하지 않았다.

원격 업로드 압축 파일·추출 stage와 로컬 전송 압축 파일은 제거했다. 실패 당시 원본 코드 백업과 비공개 진단 기록은 복구 근거로 보존했다.

## 남은 작업

최적화 서버 적용은 미완료다. 도구의 stop 대기 제한이 서버의 종료 제한보다 짧았고, 기존 서비스도 정상 종료를 완료하지 못해 systemd 종료 timeout이 발생했다. 연결 대기의 내부 원인은 후속 검증으로 남긴다. 추가 배포는 하지 않았으며 재배포 전에 종료 상태를 다루는 배포 절차를 별도 검토해야 한다.
