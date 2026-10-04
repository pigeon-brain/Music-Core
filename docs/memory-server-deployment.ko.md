# 메모리 최적화 서버 배포 결과

## 현재 적용 상태 · 0.3.90

2026-10-04, 검토한 계획의 정확한 SHA로 Core 5개(`models.py`, `catalog_sql.py`, `catalog_index.py`, `artists.py`, `state_imports.py`)·`migrations/env.py`·신규 `migrations/render.py`·Controller 13개·VERSION, 총 **21개 파일**을 실제 서버에 적용했다. 적용 보고서는 deployed/verified true, unexpected_failure false, gate_errors 없음이다.

원래 Core 전체 56개와 migration 27개 파일의 실제 SHA가 승인한 수정 전 manifest와 일치했다. 적용 후 Core 전체 56개와 migration 28개 SHA가 수정 후 manifest와 일치했고, 기존 migration revision 25개는 그대로다. 설치 의존성은 잠금 버전과 모두 같았으며 requirements.lock·프로젝트 메타데이터·설정·loaded unit의 경로/인수·unit/drop-in은 보존했다. pip 설치·DB migration/restore·unit 변경·다른 서비스 중단·음악 파일 변경은 수행하지 않았다.

기존 코드·migration·Controller·메타데이터·실제 unit와 PostgreSQL custom dump를 백업하고 실제 덤프 archive 검증을 통과했다. 활성 출력 lease 0·실행/대기 scan 0을 재확인한 뒤, 지속 TCP 연결 1개가 있는 상태에서 기존 CoreServer의 정상 stop은 **0.123초**에 끝났다. inactive/dead·Result success·code 2/status 15로 정상 종료를 확인했다. 해당 연결을 특정 SSE 요청으로 식별한 검사는 아니다.

중지 전/후 **DB 40개 테이블 전체 fingerprint·스키마·안정된 큐 값이 같았고**, 파일 교체 중에도 DB는 같았다. 재시작 후 기존 런타임 세션 복구로 `playback_sessions`만 달라졌으며 나머지 39개 테이블·스키마·안정된 큐 값은 그대로다. 최종 health 정상, 전체 21개 설치 파일 SHA와 공개 HTML/assets **11개 HTTP 본문 SHA**가 일치했다. 디스크 전용 루트 고지·Unicode 라이선스도 전체 설치 manifest에 포함했다.

성공 보고서와 읽기 사전검사의 정확한 SHA를 확인한 뒤 단일 임시 stage·전 Controller·전송 package만 정리했다. 정리 전후 현재 전체 payload·health와 코드·migration·unit·DB 백업·덤프 SHA 보존을 확인했다. 정리 중 서비스·DB 동작은 없었다. 복구용 백업은 보존한다. 실제 서버 전체 RSS/USS·CPU는 이번 적용으로 새로 측정하지 않았다. [PostgreSQL 타입·migration 계약 검토](core-postgresql-import-audit.ko.md)와 플레이어 측정 보고서의 범위를 구분한다.

## 0.3.89 실제 서버 적용

2026-10-04, 기존 Core 코드·실행 unit·암호화 설정·음악 파일을 유지하고 Controller13개 파일과 VERSION/requirements.lock, 총15개 파일을 적용했다. 설치된 암호화 의존성은 잠금 파일과 같아 pip 설치·DB migration·unit 변경·Navidrome 중단을 수행하지 않았다. 이전 코드·Controller·메타데이터·실제 unit와 PostgreSQL 덤프를 백업하고 덤프 archive를 확인했다.

활성 출력 lease0·실행/대기 scan0이며 지속 TCP 연결1개가 있는 상태에서 기존 CoreServer의 정상 systemctl stop은 **0.171초**, inactive/dead·Resultsuccess로 끝났다. Uvicorn의 정상 종료 후 SIGTERM 재발생(code2/status15)을 확인했다. 해당 TCP의 요청 URL을 직접 식별하지 않았으므로 특정 SSE 요청의 실증과 구분한다.

중지 전/후40개 테이블의 스키마·fingerprint와 안정된 큐 값이 모두 같았다. 파일 적용 중 DB·설정·Core 코드·설정된 실행 경로/인수·unit/drop-in 해시가 같았고, 재기동 뒤 기존 세션 복구로 playback_sessions만 달라졌다. 나머지39개 테이블·스키마·큐 값은 같았다. 최종health정상,15개 디스크 SHA와 공개HTML/assets11개 HTTP SHA가 일치했다. 루트 고지·Unicode 라이선스는 패키지의 디스크 파일로 확인했다.

도우미의 두 검사 오류도 남긴다. 첫 시도는 정상 SIGTERM 종료를 비정상으로, 두 번째는 ExecStart의 동적 종료 시각/코드를 설정 변경으로 판정했다. 두 번 모두 원래 서비스로 정상 복구했고 보고서/백업을 보존했다. 실제 Uvicorn/systemd 소스·설정된 D-Bus 인수를 확인하고 정상 종료/설정 비교의 회귀 검사28개를 통과한 뒤 적용했다. 제품/DB/unit에 그 오류를 우회하는 패치를 넣지 않았다.

전체 서버 RSS/USS·CPU는 이번 배포로 새로 측정하지 않았다. 재생 최적화는 [플레이어 보고서](player-optimization.ko.md), 남은 전체 범위는 [구현 현황](implementation-audit.ko.md)에 따른다.

확인일: 2026-10-04. 주소·계정·로그·DB 내용은 기록하지 않는다.

## 0.3.88의 이전 결과

Core 지연 import 8개와 재생 알림·공통 서버 진입점 2개, 공통 Controller 12개 파일, VERSION을 실제 서버에 적용했다. Windows 앱을 업데이트하려고 정상 종료한 뒤 서버 TCP 연결 0개·활성 출력 lease 0개·실행/대기 스캔 0개일 때만 배포했다. 기존 코드·실제 unit·DB 덤프를 백업했다. 실제 unit은 다른 설정을 보존하고 ExecStart의 `uvicorn core.main:app`만 `core.server`로 바꿨다. 이 작업의 기존 서버 stop은 정상 완료됐고 새 서비스가 active/running·Result success·health 정상이다.

설치 파일 24개 SHA-256과 공개 HTML·assets 11개 HTTP SHA-256이 일치한다. 나머지 Controller 루트 `THIRD_PARTY_NOTICES.txt`는 원래 공개 URL이 없는 디스크 전용 파일이다. 배포 도구가 이 파일까지 HTTP로 검사해 마지막 단계가 HTTPError로 끝났으나, 서비스에 추가 변경하지 않고 올바른 공개 경로와 디스크 파일로 나누어 읽기 검증했다. 실패한 검사를 성공한 것으로 바꾸어 숨기지 않는다.

DB 40개 테이블의 스키마는 그대로다. 코드 복사 중 fingerprint가 같았고 재기동 뒤 `playback_sessions`만 기존 만료 출력 복구로 바뀌었다. 나머지 테이블 fingerprint와 재생 세션의 안정된 큐·정체성 값은 같다. DB 마이그레이션·복원·음악 파일 수정은 수행하지 않았다. 원격 전송 파일·stage는 정리했고 코드·unit·DB 백업은 복구용으로 보존한다.

[Core 종료 설계와 29개 검사](core-graceful-shutdown.ko.md). 새 CoreServer가 열린 SSE를 끝내고 음원 바이트를 보존하는 것은 격리 subprocess에서 검증했다. 운영 서버에서 새 버전의 활성 SSE를 열고 다시 stop한 검사는 하지 않았다. 실제 서버의 전체 RSS/USS 절감율도 이번 배포로 재측정하지 않았다.

## 0.3.87의 이전 결과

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

## 0.3.87 당시 남은 작업

최적화 서버 적용은 미완료다. 도구의 stop 대기 제한이 서버의 종료 제한보다 짧았고, 기존 서비스도 정상 종료를 완료하지 못해 systemd 종료 timeout이 발생했다. 연결 대기의 내부 원인은 후속 검증으로 남긴다. 추가 배포는 하지 않았으며 재배포 전에 종료 상태를 다루는 배포 절차를 별도 검토해야 한다.
