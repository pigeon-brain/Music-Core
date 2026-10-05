# Go 원격 오프라인 준비·다운로드 후보

2026-10-06. 원격 원본의 오프라인 준비와 검증한 원본 전송을 Go 후보로 옮겼다. 운영 서버와 기본 CLI는 아직 Python/pilot이며 버전은 0.3.107이다.

## 구현

- `POST /api/offline/assets/{id}/prepare`는 등록 소스의 현재 자격 증명으로 원본 전체를 받아 SHA-256·실제 바이트 수를 계산한다. 제공자의 메타데이터 revision과 음원 해시는 구분한다. 원본 파일·음악 태그는 수정하지 않는다.
- `GET/HEAD …/content?revision=<SHA-256>`는 현재 권한·가용성·소스 revision/generation과 검증 기록을 확인한다. 해시 ETag·X-Content-SHA256·nosniff·private no-store와 기존 Range/HEAD 계약을 유지한다. 진행 중인 미검증 파일은 제공하지 않는다.
- 자산별 잠금으로 같은 곡의 준비를 합치고 동시 다운로드는 2개, 원본 전송은 180초로 제한한다. 기존 보관 한도·128MiB 디스크 여유·4MiB마다 공간 확인을 유지한다. HTTP feed는 64KiB 버퍼로 복사하며 원본 전체를 Go 메모리에 쌓지 않는다.
- 원격 I/O 중 DB 연결을 반환한다. 다운로드 후 새 트랜잭션에서 토큰·라이브러리 권한·곡/소스 상태·revision/generation·external ID를 확인하고 관련 행을 게시 완료까지 잠근다. 원래 Python의 최종 검사보다 권한·소스 결합 검사를 강화했다.
- private 디렉터리 FD에서 독점 생성한 `.part`를 Sync/rewind하고 확인한 FD 기준으로 atomic rename한다. 기존 `remote_originals` 테이블에 검증 결과를 저장한다. 실패·취소·중단·MIME/길이 오류는 완료 기록을 만들지 않는다.
- 전송 lease를 등록한 뒤 파일을 열어 trim과 경쟁하지 않게 한다. LRU는 바이트 캐시만 비우며 검증 메타데이터를 남긴다. 캐시가 제거되면 원본을 다시 받아 해시를 확인한다. 30일이 지난 검증도 다시 준비한다.
- 메타데이터가 그대로인데 원본 바이트가 달라지면 새 해시를 저장한 뒤 기존 해시 다운로드를 503/Retry-After 2로 거절한다. 따라서 이전 다운로드 목록으로 다른 원본을 전달하지 않는다.
- 디렉터리 이름 교체에도 열린 디렉터리 FD를 사용하고, 링크·하드 링크·FIFO 등 특수 파일을 따라가거나 정리하지 않는다. 단일 프로세스 소유 캐시의 재시작 때 확인한 미완료 `.part`와 용량 초과 LRU를 정리한다.
- owner 종료는 대기/실행 다운로드와 자산 잠금을 취소한다. 캐시 HTTP 전송의 write deadline을 설정하고 lease 해제를 기다린 뒤 디렉터리를 닫는다. deadline callback도 handler 반환 전에 끝나게 한다.

파일 rename 후 DB 저장이 실패하면 접근 가능한 검증 기록은 생기지 않는다. 해시 이름의 고아 바이트 파일은 남을 수 있으며 이후 LRU 정리 대상이다. 파일 시스템과 PostgreSQL이 하나의 원자 트랜잭션이라고 표현하지 않는다. 크기/해시가 검증된 캐시의 바이트를 매 요청 다시 해시하지는 않으며 private 저장소 경계를 전제로 한다.

## 검증 범위

실제 Python `RemoteOfflineCache.valid`의 입력 96개 중 SQL의 typed non-null 행으로 표현할 수 있는 **88개를 비교**했다. 누락/null 속성에서 Python 예외가 난 8개는 명시적 skip으로 분리했다. 정상 행의 30일 경계·future timestamp·fresh=false·NaN 비교 계약을 확인했다. sink fixture 9개는 Python 참고 자료이며 전체 sink 동작의 자동 동등성 검증으로 세지 않는다.

Windows 공통 검사와 Linux 교차 빌드·`go vet`를 확인했다. 실제 PostgreSQL·HTTP·Linux FD 검증은 빈 폐기용 DB와 합성 원본으로 수행한다. 운영 DB 복사·실제 음악 파일 접근·Python HTTP 실행을 사용하지 않는다. 세부 실행 결과는 [정제한 실행 기록](performance/Go-remote-offline-candidate-2026-10-06.json)에 기록한다.

최종 Linux amd64 실행은 **상위 PASS 19개·하위 사례 포함 PASS 311개·skip 9개**다. skip은 다른 OS 경계 1개와 위 Python 비정상 행 8개이며 기능 개수로 해석하지 않는다. 임시 DB·원격 작업 폴더를 정리했고 운영 health는 정상이다.

| 실제 확인한 경계 | 결과 |
|---|---|
| PostgreSQL·HTTP 21사례 | prepare SHA/크기·GET/HEAD/Range·캐시 재사용·동시 같은 곡 1회 다운로드 통과 |
| 원본 재검증 | 바이트 캐시 제거 후 재다운로드·31일 경과·같은 메타데이터의 새 바이트/해시와 이전 해시 503 통과 |
| 게시 직전 변경 | 토큰 폐기·권한 철회·소스 generation/비활성·곡/라이브러리 상태·revision·external ID 변경 시 완료 기록 없음 |
| 원본 실패 | 빈 응답·MIME/encoding 오류·본문 중단/크기 불일치·취소에 .part/잠금/slot/lease 정리 |
| Linux 캐시 FD | 링크/특수 파일 거절·디렉터리 교체·임시 파일 대체·startup orphan·LRU/lease·용량/공간·180초 타임아웃 통과 |
| 종료 회귀 | 실제 검사에서 발견한 취소 전달 지연을 수정. 종료 직후 대기 다운로드/잠금 시작을 막고 callback·lease·FD 종료 확인 |
| 로컬 content | 실제 GET/HEAD/Range·SHA ETag, 로컬 prepare 400·잘못된 revision 409·mtime을 유지한 크기 변경 409 통과 |
| 공통 원본 HTTP | 기존 실제 Python FileResponse 164개 응답 fixture와 비교한 회귀 검사 통과 |

## 남은 범위

오프라인 manifest의 정상 요청과 일반·오프라인 가사는 이후 [목록 후보](go-offline-manifest.ko.md)와 [가사 후보](go-lyrics.ko.md)로 이식·검증했다. 커버, 상세 입력 검증/405·잘못된 UUID/해시 응답, 운영 설정과 owner 활성화, Linux 외 서버 파일 어댑터와 실제 제공자 호환 검증은 남아 있다. 현재 helper는 작은 합성 검사 한도를 허용하며 운영 설정의 64MiB~64GiB·기본 512MiB 검증을 아직 연결하지 않았다. 여러 프로세스가 같은 캐시 디렉터리를 공유하는 설정은 지원하지 않는다.

전송 중 권한 변경 검사는 원본 **준비 완료 후 게시 시점**의 검사다. 이미 시작한 캐시 HTTP body의 권한을 연속 DB polling으로 다시 검사하는 기능은 아니다. 종료의 custom writer 검증을 실제 TCP backpressure 검증으로 표현하지 않는다. CGO 없는 교차 빌드는 race detector 검증도 아니다.

이번 작업은 계약 이식과 실패/복구 검사다. HTTP 속도·CPU·RSS·USS 재측정, 운영 Go 교체와 0.4.0 통합 릴리즈는 완료하지 않았다.

[원격 원본](go-remote-original.ko.md) · [원격 변환](go-remote-transcode.ko.md) · [전체 전환 상태](go-server-migration.ko.md) · [참고 구현 비교](reference-review.ko.md).
