# Go AutoDJ 설정 저장·추천 계약

2026-10-05. 제품 0.3.107의 미배포 Go 후보다. 운영 Python은 교체하지 않았다. 아래 설정 저장 검증 이후 [자동 보충·스케줄러](go-autodj-refill.ko.md)도 격리 Go owner에 연결하고 검증했다.

## 연결한 것

Go의 격리 재생 owner에 실제 Core 경로인 `PUT /api/playback/sessions/{session_id}/autodj`를 연결했다. UUID 경로·입력 검증·현재 인증·전체 큐 권한을 확인한다. 설정과 명령 영수증은 같은 PostgreSQL 트랜잭션에서 저장한다.

- 큐 권한 확인 → 영수증 재전송/해시 확인 → 버전·반복·셔플·빈 큐·채우기 기준 검사 → 믹스 소유자·참조 권한 검사 → CAS 저장과 영수증 기록 순서를 보존한다.
- 요청 해시와 사용자 credential digest를 구분한다. 재전송은 원래 영수증과 최신 세션을 반환하며, 토큰이나 현재 큐 권한이 철회됐으면 재전송도 거절한다.
- 활성화한 믹스는 원본 설정·버전의 snapshot을 보관한다. 끌 때도 snapshot은 남기고 다음 곡 대기 continuation만 제거한다. 아직 제공자에 연결되지 않거나 파일이 unavailable인 음향 기준 곡도 기존 참조 권한 계약대로 처리한다.
- 관리자라도 다른 사용자의 재생목록이나 세션을 사용할 수 없다. 정상 관리자는 다른 라이브러리의 기준 곡에 접근할 수 있다.

추천 입력·후보 선정·OpenSubsonic 음향 추천 어댑터는 독립 모듈로 구현했다. 이후 **격리된 Go `/api/discovery/preview`의 소스 조합·응답·HTTP까지 연결하고 실제 Linux에서 검증했다.** 아래는 앞선 DB helper 단독 검증이며, 원래 메타데이터 평가·최근 청취·외부 mapping·재인증을 포함한 최신 경계는 [Go Preview](go-discovery-preview.ko.md)에 구분한다.

## DB 후보 조회 단독 연결

이어서 권한 범위·가용성·중복 제외·카탈로그 규칙을 기존 SQL planner로 적용하는 후보 조회를 구현했다. 후보에는 곡/녹음/앨범 ID와 다양성 판단에 필요한 artist/artist_ids만 읽는다. 구조화된 artist와 사용자 값의 key 존재 여부를 유지하므로 명시한 null을 원본 태그로 되돌리지 않는다. 아티스트 간격이 없으면 두 artist 값도 읽지 않는다.

전체 라이브러리는 기존 제목/ID 순서를, 재생목록·음향 ID 부분집합은 첫 등장 순서를 유지한다. 빈 부분집합은 전체 라이브러리로 바뀌지 않는다. 임의의 후보 개수 제한은 추가하지 않았다. 선정된 곡만 같은 DB snapshot에서 기존 상세 응답으로 복원한다.

실제 Linux의 임시 PostgreSQL TEMP TABLE에서 권한·누락·중복·순서·녹음 제외·6개 규칙·artist override를 확인했다. 전체 상세 후보를 사용하는 기존 Go chooser와 가벼운 후보를 사용하는 chooser의 15개 전체 선정 응답이 같았고, 20,001곡을 추가한 라이브러리에서도 모두 조회했다. 관계 없는 64KiB 메타데이터는 후보에 포함되지 않았다. 이는 반환 데이터 범위 검사이며 RSS/USS 절감 측정은 아니다.

이 helper 자체는 재생목록 소유권·sonic 기준 곡의 참조 권한을 확인하지 않는다. 호출자가 인증과 참조를 같은 트랜잭션에서 확인해야 한다. 최신 Preview는 정규화된 카탈로그 SQL 조건으로 원래 Discovery 조건을 대체하지 않고 별도의 필드별 조회·원래 값 평가를 사용한다. 소스 조합·최근 청취 제외·음향 mapping·제공자 I/O 후 재인증·HTTP를 연결하고 Python의 74개 전체 응답/오류를 검증했다.

## 검증

| 대상 | 확인 |
|---|---|
| 실제 Python configure | 28개 성공·재전송·오류·검사 순서 비교 |
| 임시 PostgreSQL | 설정/원본 snapshot·참조 권한·관리자·버전/해시 충돌·권한 철회·토큰 해지 |
| 원자성·동시성 | 영수증 기록 실패의 설정 rollback, 동시 8개 같은 명령의 1회 적용/7회 재전송, 다른 명령의 1회 적용/7회 충돌 |
| 실제 Linux Go HTTP | PUT 활성화 해제·영수증 재전송·422/405·UUID·큰 양수 버전 409, 기존 원본/변환/출력/SSE 검사와 함께 통과 |
| Preview 입력 | 실제 Python 274개: 정상 105개 중 고립 surrogate 1개 제외한 104개 정규화 일치; 오류 169개 거절 |
| 후보 선정 | 실제 Python choose 145개, quota 358개, artist key 82개; 변환되는 Unicode 문자 6,340개 포함 |
| seed·셔플 | 11개 seed의 getrandbits/randrange/연속 shuffle을 기존 Python과 비교 |
| 추천 어댑터 | 실제 Python 15개 합성 HTTP 응답과 비교, 1,000개 제한·중복/순서·score 검증·확장 버전 검사 |
| 어댑터 실패 경계 | 8MiB 응답 제한·취소·리디렉션 차단·원격 오류의 주소/비밀값 비노출·확장 검사 재사용 |

Windows `go test ./...`, `go vet ./...` 및 Linux 교차 빌드와 실제 실행을 통과했다. 실제 HTTP/DB 검사에는 Python 재생 HTTP를 시작하지 않았고 임시 DB와 원격 폴더를 삭제했다. 별도 성능 비교는 하지 않았으므로 새 속도·USS/RSS 개선율은 없다.

추천 후보 선정은 문자열 seed의 기존 결과를 유지하도록 필요한 MT19937 동작을 독립 구현했다. 이 RNG는 추천 순서용이며 토큰·UUID·보안 난수에 사용하지 않는다. artist ID를 우선하고 없을 때 기존 NFKC/casefold 표기를 사용한다. 비표준 중첩 artist 값은 오류이며 전체 메타데이터 계약을 검증했다고 표현하지 않는다.

입력 parser는 잘못된 입력의 원문을 보존한다. 최신 Preview HTTP는 native 422로 거절하지만 상세 오류 위치·고립 surrogate 처리까지 완전 호환을 보장하지 않는다. 추천 어댑터는 서버 설정으로 만든 주소만 사용하며, 사용자 Preview 본문으로 접속 주소를 지정하지 않는다. 비표준 NaN/Infinity JSON 전체 응답은 Python과 동일한 복구를 보장하지 않는다.

## 다음 연결

1. 소스 조합·최근 청취/음향 mapping·제공자 I/O 후 재인증·Go Preview HTTP 연결은 격리 검증을 마쳤다. 운영 CLI 활성화는 전체 소유자 전환과 함께 검증한다.
2. AutoDJ refill의 최초 인증과 제공자 I/O 이후 재인증, 버전·lease·continuation fence, 원자 큐 추가는 격리 검증했다.
3. 두 작업자·공정한 dispatch·2초/30초 backoff·중복 작업 방지·종료 취소도 연결하고 격리 검증했다. 설정 저장 후 scheduler cooldown을 초기화한다. [최신 검증과 의도한 계약 차이](go-autodj-refill.ko.md).
4. 같은 조건 HTTP·CPU·USS/RSS 비교와 운영 전환 검증을 진행한다. 원격 소스·스캔·표준 API·오프라인·패키징 등의 남은 전체 Go 범위도 계속한다.

재현: `server-go`에서 `go test -run 'TestPlaybackAutoDJ|TestDiscovery' -v`. 실제 DB 검사는 AutoDJ는 `MUSIC_GO_PLAYBACK_TEST_DSN`, 후보 조회는 `MUSIC_GO_DISCOVERY_TEST_DSN`을 지정하고 DB명은 `musiccore_go_probe_` 접두사여야 한다. [정제한 기록](measurements/2026-10-05/go-autodj-storage.json) · [소스 검토](reference-review.ko.md#go-autodj-후보-선정-2026-10-05).
