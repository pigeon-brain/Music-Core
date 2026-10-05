# Go 공유 재생: 소스·조회·출력 연결

2026-10-05. Go 내부 서비스에 소스 조회·세션 응답·출력 임대·기기 보고·청취 기록·복구를 구현했다. 준비 승인과 SSE는 독립 모듈까지 구현했다. 이후 세션 생성·음질 저장·실제 prepare/transition 저장을 [다음 단계](go-playback-transitions.ko.md)에서 추가했다. **운영 서버 교체와 HTTP 출력 소유권 전환은 아직 하지 않았다.** 세션 목록 외 재생 요청은 기존 Python 경로다. 제품 버전은 0.3.107을 유지한다.

## 구현한 경계

- 직접 곡 선택, 일반/스마트 재생목록, 카탈로그·검색 조건, revision이 있는 앨범/재생목록 collection을 해석한다. 일반 목록의 중복 항목과 순서를 유지하며 SMART의 저장 limit과 카탈로그 전체 조회를 구분한다. 큐 20,000곡·앨범 collection 5,000곡 제한, 가용성·권한·redirect와 원본 source 정보를 보존한다.
- 세션 조회는 전체 큐 권한을 먼저 확인하고, 변경 없는 축약 응답은 현재 곡만 읽는다. raw tags에 구조화 아티스트 인덱스의 6필드를 적용한다. AutoDJ 공개 상태·대기 조건·분배 기록을 보존한다. 내부 lease digest는 공개 응답에 포함하지 않는다.
- 출력 claim은 영수증 재전송을 버전·기기 전환 검사보다 먼저 처리한다. 15초 임대와 출력 세대를 갱신하며, 만료된 claim 재전송은 출력 토큰을 다시 활성화하지 않는다. 다른 기기로 전환하려면 takeover가 필요하다.
- 보고는 임대·세대 확인 후 sequence를 비교한다. 중복 보고는 임대를 연장하거나 청취 기록을 쓰지 않는다. 일반 보고는 명령 version을 유지하고 종료·AutoDJ 대기 취소만 version을 증가시킨다. version·generation·sequence를 함께 검사해 저장한다. 큰 JSON 정수는 overflow 없이 비교한다.
- 실제 경과 시간과 재생 위치가 맞게 증가한 구간만 청취 시간을 누적한다. 곡 절반 또는 240초 기준을 넘으면 이전 playback의 이력을 세션 변경과 같은 트랜잭션에 저장한다. 종료 시 다음 곡으로 넘어가도 이전 곡의 event ID와 누적 시간을 기록한다. 이력 INSERT 실패는 세션 변경도 rollback한다.
- 복구 함수는 큐·출력 ID·이름·관측 위치를 유지하고 일시정지·lease 무효화·세대와 revision 증가를 수행한다. 이 함수는 단일 출력 소유자의 시작 경계이며 현재 proxy 후보의 시작 때 실행하지 않는다.
- 준비 승인은 90초 만료, 세션·version·generation·transport·이전 playback fence, 결정적인 다음 항목/UUID/셔플과 HMAC 검증을 이식했다. 서명 JSON의 키 순서가 달라도 Python과 상호 검증한다. 실제 원본 검사·준비용 ticket 발급·transition 저장 경로는 다음 단계에서 연결했으며, HTTP 연결과 현재 곡 ticket은 남았다.
- SSE 모듈은 사용자별 구독, 구독자별 최신 이벤트 1개, fingerprint 1,024개 LRU를 유지한다. 15초마다 최신 인증을 확인하고 종료·연결 해제 시 구독을 정리한다. 종료 신호를 나중 이벤트가 덮어쓰지 않도록 같은 mutex에서 처리한다. 실제 서버 라우트 연결은 남았다.

## 검사 범위

| 대상 | 실제 비교·검사 | 결과 |
|---|---|---|
| 출력·Context·음질 설정 입력 | Python 모델 1,726개 | native 757·위임 40·잘못된 입력 929개; claim/transition receipt 해시 219개 일치 |
| 소스 조회 | Python 소스 97개 + 앨범 숫자 변환 26개 | 격리 PostgreSQL에서도 순서·중복·권한·revision·한도 일치 |
| 세션 응답 | Python view 70개 | 오류 9개 포함; 축약·아티스트 값·공개 필드 일치 |
| 출력 상태·청취·복구 | 실제 Python 서비스 152개 | 성공 131·오류 21개, 청취 event 13개 일치 |
| 준비 승인 | Python plan 46·matches 36·서명 token 28개 | 110개 일치; 잘못된 exp의 Python TypeError 4개는 Go bool 함수에서 false로 거절 |
| 토큰 상호 검증 | Go 발급 token 4개를 실제 Python으로 검증 | 통과 |
| SSE | Python 17개 시나리오·86단계·1,142회 발행 | owner 격리·최신 이벤트·LRU·반올림·종료 결과 일치 |
| 실제 출력 저장 | 폐기용 PostgreSQL 복사본의 Go 내부 서비스 | claim 재전송·만료·전환, 보고 순서·길이·종료, 청취 원자 저장·세대 충돌·복구 통과 |
| 동시 보고 | 같은 sequence의 20개 | accepted 1개·중복 19개, 명령 version 유지 |
| 기존 동시 명령 회귀 | 같은/다른 command ID 각 20개 | 적용 1·중복 19 / 적용 1·충돌 19 |
| 빌드 | Windows 전체 `go test`·`go vet`, Linux 재생 검사·바이너리 | 통과 |

PostgreSQL 검사는 Python backend 없이 Go 함수와 DB를 직접 실행했다. 운영 데이터는 복사본 생성에만 읽었고, 시험 DB·임시 폴더·일회성 바이너리는 검사 후 정리했다. Linux 독립 테스트 바이너리는 SSE fixture를 내장한다. Go→Python 토큰 교차 검사는 로컬 Core venv에서 수행했으며 독립 Linux 바이너리의 해당 선택적 검사는 venv 부재로 skip했다. race detector는 CGO/compiler 미설정으로 실행하지 않았고, SSE 동시 발행·종료 테스트는 일반 실행으로 확인했다. [정제한 검사 기록](measurements/2026-10-05/go-playback-output.json).

## 다음 소유권 전환

세션 생성/현재 세션·명령·claim/report·quality/ticket·prepare/transition·SSE·AutoDJ를 한 소유자의 실제 HTTP 경로로 연결한다. 음질 설정 CRUD·codec header bitrate 측정·변환 전송, 실제 원본 안전 검사와 ticket revision을 이어 붙인다. Python과 혼합 writer, 권한 철회, 원본 변경, 승인 만료, 재시작 후 재연결을 검증한다. 실제 프로세스 재시작·재생 기기 검증으로 내부 recovery 함수 검사 범위를 확대하지 않는다.

그 뒤 남은 소스·스캔·오프라인·복구·운영/패키징을 이식해 Python 없는 서버를 검증하고 운영 교체한다. 같은 조건 HTTP·CPU·USS/RSS 비교 후 Windows·Linux·Android 플레이어를 함께 새 릴리즈로 배포한다. 이번 단계에는 새로운 성능 수치나 0.4.0 교체 완료 주장이 없다.

## 재현

Core venv에서 fixture generator를 실행하고 Go 검사를 수행한다. 모두 합성 데이터이며 실제 음악 파일을 사용하지 않는다.

```powershell
$env:PYTHONPATH = (Get-Location).Path
.\.venv\Scripts\python.exe server-go/integration/playback_output_input_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_sources_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_view_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_output_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_prepared_fixture.py
.\.venv\Scripts\python.exe server-go/integration/playback_events_fixture.py
```

`TestPlaybackStoragePostgres`와 `TestPlaybackSourcesPostgres`는 각각 `MUSIC_GO_PLAYBACK_TEST_DSN`, `MUSIC_GO_PLAYBACK_SOURCES_TEST_DSN`을 사용한다. DB명이 `musiccore_go_probe_`로 시작할 때만 실행하며 운영 DB에는 지정하지 않는다. 참고 구현과 계약 차이는 [공유 재생 분석](reference-review.ko.md#go-공유-재생-계약-분석--2026-10-05)을 따른다.
